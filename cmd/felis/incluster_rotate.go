package main

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	neturl "net/url"
	"os"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/authfactor"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/operator"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/randid"
	"felis.lolicon.best/internal/registrygate"

	"github.com/jackc/pgx/v5"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	dbPasswordSecret   = "felis-db-password"
	registryDeployment = "registry"

	kindRegistry   = "registry"
	kindForwarding = "forwarding"
	kindDB         = "db"

	// scramIterations is PostgreSQL's default scram_iterations.
	scramIterations = 4096
)

// rotateCredential replaces one generated credential and restarts what reads it; felis-api itself restarts once the task ends.
func (c *inClusterNodeControl) rotateCredential(ctx context.Context, kind string, stage func(string), out io.Writer) error {
	stage("rotate")
	switch kind {
	case kindRegistry:
		return c.rotateRegistryAuth(ctx, out)
	case kindForwarding:
		return c.rotateForwardingSecret(ctx, out)
	case kindDB:
		return c.rotateDBPassword(ctx, out)
	}
	ct, ok := callerToken(kind)
	if !ok {
		return fmt.Errorf("unknown credential %q (one of %s)", kind, strings.Join(rotationKinds(), ", "))
	}
	return c.rotateCallerToken(ctx, ct, out)
}

func (c *inClusterNodeControl) rotateCallerToken(ctx context.Context, ct naming.CallerToken, out io.Writer) error {
	if ct.Caller == "ops" || ct.Caller == "velocity" {
		if err := c.totpUnderFactorKey(ctx); err != nil {
			return err
		}
	}
	tok := randid.Hex(32)
	replicaNS := map[string]string{"minecraft": c.worldNamespace(), "build": c.buildNamespace()}[ct.Replica]
	if err := c.patchReplicatedSecret(ctx, replicaNS, ct.Secret, map[string][]byte{naming.ServiceTokenSecretKey: []byte(tok)}, out); err != nil {
		return err
	}
	switch ct.Caller {
	case "ops":
		// felis-api restarts once the task ends.
	case "velocity":
		return afterChange(c.restartProxy(ctx, out))
	case "limbo":
		if err := c.restartLoginSpace(ctx); err != nil {
			return afterChange(fmt.Errorf("restart the login space: %w", err))
		}
		fmt.Fprintln(out, "The login space restarts on the new token.")
	case "build":
		fmt.Fprintln(out, "The next build reads the new token; a build fetching its context at this moment can be started again.")
	case "mod":
		fmt.Fprintln(out, "Write the new token to felis-link.properties on every server with the link mod; /link fails there until then.")
	default:
		return fmt.Errorf("no restart step for caller %q", ct.Caller)
	}
	return nil
}

// patchReplicatedSecret patches the Secret in the control namespace and in its replica namespace, if any.
func (c *inClusterNodeControl) patchReplicatedSecret(ctx context.Context, replicaNS, name string, data map[string][]byte, out io.Writer) error {
	if err := c.patchSecret(ctx, c.controlNS, name, data, out); err != nil {
		return err
	}
	if replicaNS == "" || replicaNS == c.controlNS {
		return nil
	}
	return afterChange(c.patchSecret(ctx, replicaNS, name, data, out))
}

func (c *inClusterNodeControl) rotateRegistryAuth(ctx context.Context, out io.Writer) error {
	tokens := map[string][]byte{}
	for _, p := range registrygate.Principals {
		tokens[p] = []byte(randid.Hex(32))
	}
	if err := c.patchSecret(ctx, c.controlNS, naming.RegistryAuthSecretName, tokens, out); err != nil {
		return err
	}
	if err := c.restartWorkload(ctx, registryDeployment); err != nil {
		return afterChange(fmt.Errorf("restart the registry: %w", err))
	}
	fmt.Fprintln(out, "The registry restarts on the new tokens; a build pushing its image at this moment can be started again.")
	return nil
}

func (c *inClusterNodeControl) rotateForwardingSecret(ctx context.Context, out io.Writer) error {
	ns := c.worldNamespace()
	restart, held, err := gamePods(ctx, c.cl, ns, time.Now())
	if err != nil {
		return err
	}
	tok := randid.Hex(32)
	if err := c.patchReplicatedSecret(ctx, ns, naming.ForwardingSecretName, map[string][]byte{naming.ForwardingSecretKey: []byte(tok)}, out); err != nil {
		return err
	}
	for i := range restart {
		p := &restart[i]
		if err := c.cl.Delete(ctx, p, client.Preconditions{UID: &p.UID}); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return afterChange(fmt.Errorf("restart %s: %w", p.Labels[v1alpha1.LabelServer], err))
		}
	}
	fmt.Fprintf(out, "%d servers restart on the new secret.\n", len(restart))
	if len(held) > 0 {
		fmt.Fprintf(out, "Left running because a backup, restore or file write holds the world: %s. Players cannot join until it restarts: stop and start it in the panel once that finishes.\n", strings.Join(held, ", "))
	}
	return afterChange(c.restartProxy(ctx, out))
}

// rotateDBPassword changes felis-api's own role password, then the felis.toml copies that carry it.
func (c *inClusterNodeControl) rotateDBPassword(ctx context.Context, out io.Writer) error {
	if c.db == nil {
		return errors.New("felis-api has no database connection")
	}
	moved, err := c.settleDBPassword(ctx, out)
	if err != nil {
		return fmt.Errorf("complete the previous password change: %w", err)
	}
	if moved {
		return savedError{errors.New("this run completed the previous password change; rotate again once felis-api has restarted")}
	}
	cfg, sec, err := c.loadClusterConfig(ctx)
	if err != nil {
		return err
	}
	u, err := neturl.Parse(cfg.Database.URL)
	if err != nil {
		return fmt.Errorf("[database] url in felis.toml: %w", err)
	}
	if u.User == nil || u.User.Username() == "" {
		return errors.New("[database] url in felis.toml names no role")
	}
	role := u.User.Username()
	old, hasOld := u.User.Password()
	password := randid.Hex(32)
	u.User = neturl.UserPassword(role, password)
	next := u.String()
	sec.Data[pendingDBURLKey] = []byte(next)
	if err := c.updateConfigSecret(ctx, sec); err != nil {
		return err
	}
	alterErr := c.setRolePassword(ctx, role, password)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if loginErr := c.loginDB(ctx, next); loginErr != nil {
		if alterErr == nil && hasOld {
			alterErr = c.setRolePassword(ctx, role, old)
		}
		refused := fmt.Errorf("the new password does not work; within a minute felis-api checks which password PostgreSQL accepts and keeps that one: %w",
			errors.Join(alterErr, loginErr))
		return outcomeError{refused, nodecontrol.OutcomeUnknown}
	}
	if _, err := c.settleDBPassword(ctx, out); err != nil {
		return savedError{fmt.Errorf("PostgreSQL has the new password, and felis-api finishes storing it after its restart: %w", err)}
	}
	fmt.Fprintf(out, "Role %s: password changed, and felis.toml carries it.\n", role)
	return nil
}

// pendingDBURLKey holds the database URL of a rotation in Secret felis-config until felis.toml carries the password PostgreSQL accepts.
const pendingDBURLKey = "database-url.next"

// settleDBPassword ends a rotation on the password PostgreSQL accepts; moved reports that felis-api still runs on another one.
func (c *inClusterNodeControl) settleDBPassword(ctx context.Context, out io.Writer) (moved bool, err error) {
	cfg, sec, err := c.loadClusterConfig(ctx)
	if err != nil {
		return false, err
	}
	next, pending := sec.Data[pendingDBURLKey]
	if !pending {
		return false, nil
	}
	if nextErr := c.loginDB(ctx, string(next)); nextErr == nil {
		cfg.Database.URL = string(next)
	} else if oldErr := c.loginDB(ctx, cfg.Database.URL); oldErr != nil {
		return false, fmt.Errorf("log in to PostgreSQL with the new and with the previous password: %w", errors.Join(nextErr, oldErr))
	}
	if err := c.storeDBURL(ctx, sec, cfg, out); err != nil {
		return false, err
	}
	return c.cfg != nil && c.cfg.Database.URL != cfg.Database.URL, nil
}

// storeDBURL writes the copies first, since the write of felis.toml also removes the key a cut rotation is recovered from.
func (c *inClusterNodeControl) storeDBURL(ctx context.Context, sec *corev1.Secret, cfg *config.Config, out io.Writer) error {
	raw, err := encodeConfig(cfg)
	if err != nil {
		return err
	}
	if err := c.copyConfigSecret(ctx, cfg, raw); err != nil {
		return err
	}
	u, err := neturl.Parse(cfg.Database.URL)
	if err != nil {
		return errors.New("[database] url in felis.toml is not a URL")
	}
	if password, ok := u.User.Password(); ok {
		err := c.patchSecret(ctx, c.controlNS, dbPasswordSecret, map[string][]byte{"password": []byte(password)}, out)
		if client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	delete(sec.Data, pendingDBURLKey)
	_, err = c.writeConfigSecret(ctx, sec, cfg)
	return err
}

func (c *inClusterNodeControl) setRolePassword(ctx context.Context, role, password string) error {
	salt := make([]byte, 16)
	rand.Read(salt)
	verifier, err := scramVerifier(password, salt, scramIterations)
	if err != nil {
		return err
	}
	_, err = c.db.ExecContext(ctx, alterRoleSQL(role, verifier))
	return err
}

func connectDB(ctx context.Context, url string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	return conn.Close(ctx)
}

// totpUnderFactorKey refuses while a TOTP secret still opens only with a key derived from the ops or proxy token.
func (c *inClusterNodeControl) totpUnderFactorKey(ctx context.Context) error {
	key := deriveFactorSecretKey()
	if key == nil {
		return errors.New("felis-api has no dedicated TOTP key (Secret felis-factor-key)")
	}
	if c.db == nil {
		return errors.New("felis-api has no database connection")
	}
	tokens, err := internalCallerTokens(os.Getenv)
	if err != nil {
		return err
	}
	legacy := deriveLegacyFactorKeys(tokens)
	rows, err := c.db.QueryContext(ctx, "SELECT user_id::text, secret_enc FROM user_totp")
	if err != nil {
		return fmt.Errorf("read the TOTP secrets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var uid string
		var blob []byte
		if err := rows.Scan(&uid, &blob); err != nil {
			return fmt.Errorf("read the TOTP secrets: %w", err)
		}
		if _, err := authfactor.DecryptSecret(key, uid, blob); err == nil {
			continue
		}
		for _, k := range legacy {
			if _, err := authfactor.DecryptSecret(k, uid, blob); err == nil {
				return fmt.Errorf("user %s's TOTP secret still uses the old key: restart felis-api so it moves the secret, then rotate again", uid)
			}
		}
	}
	return rows.Err()
}

// patchSecret replaces keys of an existing Secret; felis-api may write these Secrets but not read them.
func (c *inClusterNodeControl) patchSecret(ctx context.Context, ns, name string, data map[string][]byte, out io.Writer) error {
	body, err := json.Marshal(map[string]any{"data": data})
	if err != nil {
		return err
	}
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
	if err := c.cl.Patch(ctx, sec, client.RawPatch(types.MergePatchType, body)); err != nil {
		return fmt.Errorf("write Secret %s/%s: %w", ns, name, err)
	}
	fmt.Fprintf(out, "Secret %s/%s: updated.\n", ns, name)
	return nil
}

func (c *inClusterNodeControl) restartProxy(ctx context.Context, out io.Writer) error {
	switch err := c.restartWorkload(ctx, platform.VelocityName); {
	case apierrors.IsNotFound(err):
		fmt.Fprintln(out, "This installation runs no game proxy.")
	case err != nil:
		return fmt.Errorf("restart the game proxy: %w", err)
	default:
		fmt.Fprintln(out, "The game proxy restarts: players on it are disconnected and can rejoin.")
	}
	return nil
}

func (c *inClusterNodeControl) restartLoginSpace(ctx context.Context) error {
	var pods corev1.PodList
	if err := c.cl.List(ctx, &pods, client.InNamespace(c.worldNamespace()), client.MatchingLabels{
		v1alpha1.LabelServer:    naming.SystemLoginServer,
		v1alpha1.LabelManagedBy: operator.ManagedByValue,
	}); err != nil {
		return err
	}
	for i := range pods.Items {
		if err := c.cl.Delete(ctx, &pods.Items[i]); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

func (c *inClusterNodeControl) buildNamespace() string {
	if c.cfg != nil && strings.TrimSpace(c.cfg.Registry.BuildNamespace) != "" {
		return c.cfg.Registry.BuildNamespace
	}
	return platform.DefaultBuildNamespace
}

// gamePods splits the servers' running pods into those to restart and the servers a maintenance job holds.
func gamePods(ctx context.Context, cl client.Client, ns string, now time.Time) ([]corev1.Pod, []string, error) {
	var pods corev1.PodList
	if err := cl.List(ctx, &pods, client.InNamespace(ns), client.MatchingLabels{v1alpha1.LabelManagedBy: operator.ManagedByValue}); err != nil {
		return nil, nil, fmt.Errorf("list the servers' pods: %w", err)
	}
	var jobs batchv1.JobList
	if err := cl.List(ctx, &jobs, client.InNamespace(ns)); err != nil {
		return nil, nil, fmt.Errorf("list the maintenance Jobs: %w", err)
	}
	var restart []corev1.Pod
	var held []string
	for _, p := range pods.Items {
		if p.DeletionTimestamp != nil {
			continue
		}
		server := p.Labels[v1alpha1.LabelServer]
		var ms v1alpha1.MinecraftServer
		if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: server}, &ms); client.IgnoreNotFound(err) != nil {
			return nil, nil, fmt.Errorf("read server %s: %w", server, err)
		}
		if kind, ok := maintenance.Holder(server, ms.Annotations, jobs.Items, now); ok {
			held = append(held, server+" ("+kind+")")
			continue
		}
		restart = append(restart, p)
	}
	return restart, held, nil
}

func callerToken(name string) (naming.CallerToken, bool) {
	for _, ct := range naming.CallerTokens {
		if ct.Caller == name {
			return ct, true
		}
	}
	return naming.CallerToken{}, false
}

func rotationKinds() []string {
	kinds := make([]string, 0, len(naming.CallerTokens)+3)
	for _, ct := range naming.CallerTokens {
		kinds = append(kinds, ct.Caller)
	}
	return append(kinds, kindRegistry, kindForwarding, kindDB)
}

// scramVerifier is a SCRAM-SHA-256 verifier (RFC 5802/7677), so ALTER ROLE never carries the password.
func scramVerifier(password string, salt []byte, iterations int) (string, error) {
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return "", err
	}
	mac := func(msg string) []byte {
		h := hmac.New(sha256.New, salted)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac("Client Key"))
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iterations, b64(salt), b64(stored[:]), b64(mac("Server Key"))), nil
}

func alterRoleSQL(role, verifier string) string {
	return "ALTER ROLE \"" + strings.ReplaceAll(role, `"`, `""`) + "\" WITH PASSWORD '" + verifier + "';\n"
}
