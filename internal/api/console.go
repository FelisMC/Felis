package api

import (
	"context"
	"fmt"
	"net/url"
	"sync"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/rcon"
	"felis.lolicon.best/internal/software"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Console separates reply-dependent RCON calls from interactive submissions.
type Console interface {
	RunCommand(ctx context.Context, name, command string) (string, error)
	SubmitCommand(ctx context.Context, name, command string, preferStdin bool) (ConsoleCommandResult, error)
	// RunExclusive keeps other callers off the server's RCON session until fn returns, so text that arrives late still reaches fn.
	RunExclusive(ctx context.Context, name string, fn func(run runCommandFunc) error) error
}

type runCommandFunc func(command string) (string, error)

type ConsoleCommandResult struct {
	Name      string `json:"name"`
	Output    string `json:"output"`
	Transport string `json:"transport"`
}

type consoleRCON interface {
	ExecuteContext(context.Context, string) (string, error)
	SetDeadline(time.Time) error
	Ready() bool
	Close() error
}

// keptSessionIdle closes a server's RCON session after this long unused.
const keptSessionIdle = 2 * time.Minute

type K8sConsole struct {
	c             client.Client
	clientset     kubernetes.Interface
	config        *rest.Config
	namespace     string
	timeout       time.Duration
	submitTimeout time.Duration
	dial          func(string, string, time.Duration) (consoleRCON, error)
	sessions      *rcon.Pool[consoleRCON]
	executor      func(*rest.Config, string, *url.URL) (remotecommand.Executor, error)
	mu            sync.Mutex
	slots         map[string]*consoleSlot
}

func NewK8sConsole(c client.Client, cs kubernetes.Interface, config *rest.Config, namespace string) *K8sConsole {
	k := &K8sConsole{
		c: c, clientset: cs, config: config, namespace: namespace,
		timeout: 5 * time.Second, submitTimeout: 10 * time.Second,
		dial: func(addr, password string, timeout time.Duration) (consoleRCON, error) {
			return rcon.Dial(addr, password, timeout)
		},
		executor: remotecommand.NewSPDYExecutor,
	}
	k.sessions = rcon.NewPool(func(addr, password string, timeout time.Duration) (consoleRCON, error) {
		return k.dial(addr, password, timeout)
	}, keptSessionIdle)
	return k
}

// RunCommand reports dial, authentication and Secret errors as ErrConsoleUnavailable, keeping the cause for logs.
func (k *K8sConsole) RunCommand(ctx context.Context, name, command string) (string, error) {
	var out string
	err := k.RunExclusive(ctx, name, func(run runCommandFunc) error {
		var err error
		out, err = run(command)
		return err
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

func (k *K8sConsole) RunExclusive(ctx context.Context, name string, fn func(run runCommandFunc) error) error {
	ms, err := k.consoleServer(ctx, name)
	if err != nil {
		return err
	}
	err = k.withRCON(ctx, ms, func(conn consoleRCON) error {
		return fn(func(command string) (string, error) { return conn.ExecuteContext(ctx, command) })
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrConsoleUnavailable, err)
	}
	return nil
}

func (k *K8sConsole) consoleServer(ctx context.Context, name string) (*v1alpha1.MinecraftServer, error) {
	var ms v1alpha1.MinecraftServer
	if err := k.c.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: name}, &ms); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, ErrNotFound
		}
		return nil, errConsoleUnsent
	}
	return &ms, nil
}

// errConsoleUnsent reports a command that never reached the server.
var errConsoleUnsent = fmt.Errorf("%w: %w", rcon.ErrDial, ErrConsoleUnavailable)

// withRCON runs fn on the server's kept session under the caller's deadline; an error wrapping rcon.ErrDial means nothing was sent.
func (k *K8sConsole) withRCON(ctx context.Context, ms *v1alpha1.MinecraftServer, fn func(consoleRCON) error) error {
	if ctx.Err() != nil || !ms.Spec.Rcon.Enabled {
		return errConsoleUnsent
	}

	password, err := k.rconPassword(ctx, ms)
	if err != nil {
		return errConsoleUnsent
	}

	timeout := k.timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if dl, ok := ctx.Deadline(); ok {
		if remaining := time.Until(dl); remaining <= 0 {
			return errConsoleUnsent
		} else if remaining < timeout {
			timeout = remaining
		}
	}

	return k.sessions.Do(ctx, rconEndpoint(ms), password, timeout, func(conn consoleRCON) error {
		if ms.Spec.Software != nil && software.HangsOnStop(ms.Spec.Software.MinecraftVersion) {
			defer conn.Close()
		}
		if ctx.Err() != nil {
			return errConsoleUnsent
		}
		// Honor longer caller timeouts so large-world save-all flushes can finish.
		if dl, ok := ctx.Deadline(); ok {
			if err := conn.SetDeadline(dl); err != nil {
				return errConsoleUnsent
			}
		}
		return fn(conn)
	})
}

func rconEndpoint(server *v1alpha1.MinecraftServer) string {
	port := server.Spec.Rcon.Port
	if port <= 0 {
		port = rcon.DefaultPort
	}
	return fmt.Sprintf("%s.%s.svc.cluster.local:%d", server.Name, server.Namespace, port)
}

func (k *K8sConsole) rconPassword(ctx context.Context, server *v1alpha1.MinecraftServer) (string, error) {
	ref := server.Spec.Rcon.SecretRef
	if ref.Name == "" || ref.Key == "" {
		return "", fmt.Errorf("rcon.secretRef.name and .key are required when rcon is enabled")
	}
	var secret corev1.Secret
	if err := k.c.Get(ctx, types.NamespacedName{Namespace: server.Namespace, Name: ref.Name}, &secret); err != nil {
		return "", err
	}
	b, ok := secret.Data[ref.Key]
	if !ok {
		return "", fmt.Errorf("secret %q has no key %q", ref.Name, ref.Key)
	}
	return string(b), nil
}
