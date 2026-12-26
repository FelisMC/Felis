package operator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/rcon"
	"felis.lolicon.best/internal/software"
)

// PlayerCount.Known=false means unreadable, not empty, and does not imply a readiness failure.
type PlayerCount struct {
	Online int32
	Max    int32
	Known  bool
	// Stalled means the process is there but does not answer, as when its main thread or all of it hangs.
	Stalled bool
}

// Prober readiness depends on RCON authentication; player counts are advisory, while Save waits for command completion.
type Prober interface {
	Probe(ctx context.Context, addr, password string) (PlayerCount, error)
	Save(ctx context.Context, addr, password string) error
	Commands(ctx context.Context, addr, password string, commands []string) error
	Broadcast(ctx context.Context, addr, password, text string) error
}

type RconProber struct {
	Timeout     time.Duration
	SaveTimeout time.Duration
	// Pool keeps a session per server between probes; nil opens one per call.
	Pool *rcon.Pool[*rcon.Conn]
}

// keptSessionIdle outlasts the slowest probe interval, so a running server keeps one session.
const keptSessionIdle = 3 * time.Minute

func NewRconProber() RconProber {
	return RconProber{Pool: rcon.NewPool(rcon.Dial, keptSessionIdle)}
}

// prober opens a session per call for versions that never exit while a session stays open.
func (r *Reconciler) prober(server *v1alpha1.MinecraftServer) Prober {
	p, pooled := r.Prober.(RconProber)
	if !pooled || server.Spec.Software == nil || !software.HangsOnStop(server.Spec.Software.MinecraftVersion) {
		return r.Prober
	}
	p.Pool = nil
	return p
}

// defaultSaveTimeout bounds the explicit flush; timeout still permits normal SIGTERM shutdown saving within pod grace.
const defaultSaveTimeout = 30 * time.Second

const stopCommandsTimeout = 30 * time.Second

func boundTimeout(ctx context.Context, d, def time.Duration) time.Duration {
	if d <= 0 {
		d = def
	}
	if dl, ok := ctx.Deadline(); ok {
		if remaining := time.Until(dl); remaining > 0 && remaining < d {
			d = remaining
		}
	}
	return d
}

// session runs fn on the server's session; repeatable commands get a second try when a kept session failed.
func (p RconProber) session(ctx context.Context, addr, password string, repeatable bool, fn func(*rcon.Conn) error) error {
	timeout := boundTimeout(ctx, p.Timeout, 5*time.Second)
	if p.Pool == nil {
		conn, err := rcon.Dial(addr, password, timeout)
		if err != nil {
			return fmt.Errorf("%w: %w", rcon.ErrDial, err)
		}
		defer conn.Close()
		return fn(conn)
	}
	if repeatable {
		return p.Pool.DoAgain(ctx, addr, password, timeout, fn)
	}
	return p.Pool.Do(ctx, addr, password, timeout, fn)
}

// Probe returns success after authentication even when list fails or cannot be parsed, avoiding readiness flaps from count sampling.
func (p RconProber) Probe(ctx context.Context, addr, password string) (PlayerCount, error) {
	timeout := boundTimeout(ctx, p.Timeout, 5*time.Second)
	var pc PlayerCount
	err := p.session(ctx, addr, password, true, func(conn *rcon.Conn) error {
		if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
			return err
		}
		players, reply, read, err := rcon.ListPlayers(conn.Execute)
		if err != nil {
			var timeout net.Error
			pc.Stalled = reply == "" && errors.As(err, &timeout) && timeout.Timeout()
			return err
		}
		pc = PlayerCount{Online: players.Online, Max: players.Max, Known: read}
		return nil
	})
	if errors.Is(err, rcon.ErrDial) {
		return PlayerCount{Stalled: unresponsive(err)}, err
	}
	if err != nil {
		return PlayerCount{Stalled: pc.Stalled}, nil
	}
	return pc, nil
}

// unresponsive tells a process that refuses or ignores a session from a network that never reached it.
func unresponsive(err error) bool {
	var op *net.OpError
	return errors.Is(err, syscall.ECONNREFUSED) || errors.As(err, &op) && op.Op == "read" && op.Timeout()
}

// probeFailureMessage names the kind of failure in a stable sentence.
func probeFailureMessage(err error) (string, bool) {
	var netErr net.Error
	switch {
	case errors.Is(err, rcon.ErrAuthFailed):
		return "RCON authentication failed", true
	case errors.Is(err, syscall.ECONNREFUSED):
		return "RCON connection refused", true
	case errors.As(err, &netErr) && netErr.Timeout():
		return "RCON connection timed out", true
	default:
		return "RCON probe failed; the operator log has the error", false
	}
}

// Save accepts any reply because loader-specific wording differs; a response marks completion on the server thread.
func (p RconProber) Save(ctx context.Context, addr, password string) error {
	return p.session(ctx, addr, password, true, func(conn *rcon.Conn) error {
		// A stop may follow, and Minecraft 1.14 and 1.15 never exit while a session is open.
		defer conn.Close()
		if err := conn.SetDeadline(time.Now().Add(boundTimeout(ctx, p.SaveTimeout, defaultSaveTimeout))); err != nil {
			return err
		}
		return rcon.SaveWorld(ctx, conn.Execute)
	})
}

func (p RconProber) Commands(ctx context.Context, addr, password string, commands []string) error {
	if len(commands) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, stopCommandsTimeout)
	defer cancel()
	return p.session(ctx, addr, password, false, func(conn *rcon.Conn) error {
		// Closed for the same reason as in Save.
		defer conn.Close()
		deadline, _ := ctx.Deadline()
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
		for _, command := range commands {
			if _, err := conn.ExecuteContext(ctx, command); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p RconProber) Broadcast(ctx context.Context, addr, password, text string) error {
	timeout := boundTimeout(ctx, p.Timeout, 5*time.Second)
	return p.session(ctx, addr, password, false, func(conn *rcon.Conn) error {
		if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
			return err
		}
		_, err := conn.Execute(tellrawCommand(text))
		return err
	})
}

// tellrawCommand escapes non-ASCII as JSON Unicode so RCON implementations without UTF-8 support preserve chat text.
func tellrawCommand(text string) string {
	component, _ := json.Marshal(map[string]string{"text": text, "color": "yellow"})
	var b strings.Builder
	b.WriteString("tellraw @a ")
	for _, r := range string(component) {
		switch {
		case r < 0x80:
			b.WriteRune(r)
		case r > 0xFFFF:
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}
