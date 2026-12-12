package main

import (
	"context"
	"crypto/rand"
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
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/operator"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/registrygate"

	"github.com/jackc/pgx/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const dbPasswordSecret = "felis-db-password"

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
	tok, err := randomToken()
	if err != nil {
		return fmt.Errorf("generate a token: %w", err)
	}
	namespaces := []string{c.controlNS}
	if ns := map[string]string{"minecraft": c.worldNamespace(), "build": c.buildNamespace()}[ct.Replica]; ns != "" && ns != c.controlNS {
		namespaces = append(namespaces, ns)
	}
	for _, ns := range namespaces {
		if err := c.patchSecret(ctx, ns, ct.Secret, map[string][]byte{naming.ServiceTokenSecretKey: []byte(tok)}, out); err != nil {
			return err
		}
	}
	switch ct.Caller {
	case "velocity":
		return c.restartProxy(ctx, out)
	case "limbo":
		if err := c.restartLoginSpace(ctx); err != nil {
			return fmt.Errorf("restart the login space: %w", err)
		}
		fmt.Fprintln(out, "The login space restarts on the new token.")
	case "build":
		fmt.Fprintln(out, "The next build reads the new token; a build fetching its context at this moment can be started again.")
	}
	return nil
}

func (c *inClusterNodeControl) rotateRegistryAuth(ctx context.Context, out io.Writer) error {
	tokens := map[string][]byte{}
	for _, p := range registrygate.Principals {
		tok, err := randomToken()
		if err != nil {
			return fmt.Errorf("generate a token: %w", err)
		}
		tokens[p] = []byte(tok)
	}
	if err := c.patchSecret(ctx, c.controlNS, naming.RegistryAuthSecretName, tokens, out); err != nil {
		return err
	}
	if err := c.restartDeployment(ctx, registryDeployment); err != nil {
		return fmt.Errorf("restart the registry: %w", err)
	}
	fmt.Fprintln(out, "The registry restarts on the new tokens; a build pushing its image at this moment can be started again.")
	return nil
}

func (c *inClusterNodeControl) rotateForwardingSecret(ctx context.Context, out io.Writer) error {
	ns := c.worldNamespace()
	restart, held, err := tokenRotator{cl: c.cl, minecraftNS: ns, now: time.Now}.gamePods(ctx)
	if err != nil {
		return err
	}
	tok, err := randomToken()
	if err != nil {
		return fmt.Errorf("generate a secret: %w", err)
	}
	namespaces := []string{c.controlNS}
	if ns != c.controlNS {
		namespaces = append(namespaces, ns)
	}
	for _, n := range namespaces {
		if err := c.patchSecret(ctx, n, naming.ForwardingSecretName, map[string][]byte{naming.ForwardingSecretKey: []byte(tok)}, out); err != nil {
			return err
		}
	}
	for i := range restart {
		p := &restart[i]
		if err := c.cl.Delete(ctx, p, client.Preconditions{UID: &p.UID}); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return fmt.Errorf("restart %s: %w", p.Labels[v1alpha1.LabelServer], err)
		}
	}
	fmt.Fprintf(out, "%d servers restart on the new secret.\n", len(restart))
	if len(held) > 0 {
		fmt.Fprintf(out, "Left running because a backup, restore or file write holds the world: %s. Players cannot join until it restarts: stop and start it in the panel once that finishes.\n", strings.Join(held, ", "))
	}
	return c.restartProxy(ctx, out)
}

// rotateDBPassword changes felis-api's own role password, then the felis.toml copies that carry it.
func (c *inClusterNodeControl) rotateDBPassword(ctx context.Context, out io.Writer) error {
	if c.db == nil {
		return errors.New("felis-api has no database connection")
	}
	cfg, sec, err := c.loadClusterConfig(ctx)
	if err != nil {
		return err
	}
	u, err := neturl.Parse(cfg.Database.URL)
	if err != nil || u.User == nil || u.User.Username() == "" {
		return errors.New("[database] url in felis.toml names no role")
	}
	role := u.User.Username()
	old, hasOld := u.User.Password()
	password, err := randomToken()
	if err != nil {
		return fmt.Errorf("generate a password: %w", err)
	}
	next, err := withPassword(cfg.Database.URL, password)
	if err != nil {
		return err
	}
	if err := c.setRolePassword(ctx, role, password); err != nil {
		return fmt.Errorf("set the role's password: %w", err)
	}
	restore := func(cause error) error {
		if !hasOld {
			return cause
		}
		if err := c.setRolePassword(ctx, role, old); err != nil {
			return fmt.Errorf("%w; putting the old password back also failed: %v", cause, err)
		}
		return fmt.Errorf("%w; the old password is back in place", cause)
	}
	if err := connectDB(ctx, next); err != nil {
		return restore(fmt.Errorf("the database does not accept the new password: %w", err))
	}
	cfg.Database.URL = next
	if err := c.saveClusterConfig(ctx, sec, cfg); err != nil {
		return restore(err)
	}
	fmt.Fprintf(out, "Role %s: password changed, and felis.toml carries it.\n", role)
	return c.patchSecret(ctx, c.controlNS, dbPasswordSecret, map[string][]byte{"password": []byte(password)}, out)
}

func (c *inClusterNodeControl) setRolePassword(ctx context.Context, role, password string) error {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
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

// totpUnderFactorKey refuses while a TOTP secret is still sealed with a key derived from the ops or proxy token.
func (c *inClusterNodeControl) totpUnderFactorKey(ctx context.Context) error {
	key := deriveFactorSecretKey(os.Getenv("FELIS_FACTOR_KEY"))
	if key == nil {
		return errors.New("felis-api has no dedicated TOTP key (Secret felis-factor-key)")
	}
	if c.db == nil {
		return nil
	}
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
		if _, err := authfactor.DecryptSecret(key, uid, blob); err != nil {
			return fmt.Errorf("user %s's TOTP secret still uses the old key: restart felis-api so it moves the secret, then rotate again", uid)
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
	switch err := c.restartDeployment(ctx, platform.VelocityName); {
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
