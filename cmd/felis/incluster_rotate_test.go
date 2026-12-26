package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"io"
	neturl "net/url"
	"strings"
	"testing"

	"felis.lolicon.best/internal/platform"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

var errNotServed = errors.New("roleServer serves ALTER ROLE and logins only")

// roleServer stands in for PostgreSQL with one role; takes and answers say whether an ALTER ROLE reaches it and whether its answer comes back.
type roleServer struct {
	verifier       string
	takes, answers bool
}

func (s *roleServer) Connect(context.Context) (driver.Conn, error) { return s, nil }
func (s *roleServer) Driver() driver.Driver                        { return nil }
func (s *roleServer) Prepare(string) (driver.Stmt, error)          { return nil, errNotServed }
func (s *roleServer) Begin() (driver.Tx, error)                    { return nil, errNotServed }
func (s *roleServer) Close() error                                 { return nil }

func (s *roleServer) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if s.takes {
		s.verifier = strings.Split(query, "'")[1]
	}
	if !s.answers {
		return nil, errors.New("connection reset by peer")
	}
	return driver.RowsAffected(0), nil
}

func (s *roleServer) login(_ context.Context, url string) error {
	u, err := neturl.Parse(url)
	if err != nil {
		return err
	}
	// A verifier reads SCRAM-SHA-256$iterations:salt$stored:server.
	parts := strings.FieldsFunc(s.verifier, func(r rune) bool { return r == '$' || r == ':' })
	salt, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return err
	}
	password, _ := u.User.Password()
	given, err := scramVerifier(password, salt, scramIterations)
	if err != nil {
		return err
	}
	if given != s.verifier {
		return errors.New("password authentication failed")
	}
	return nil
}

func TestACutPasswordRotationEndsOnThePasswordPostgreSQLAccepts(t *testing.T) {
	const ns = "felis"
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	settings := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.ConfigSecretName},
		Data:       map[string][]byte{platform.ConfigSecretKey: []byte("[database]\nurl = \"postgres://felis:before@db/felis\"\n")},
	}
	before, err := scramVerifier("before", []byte("salt of the role"), scramIterations)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                  string
		takes, answers, saves bool
	}{
		{"PostgreSQL's answer is lost", true, false, true},
		{"PostgreSQL never gets the new password", false, false, true},
		{"felis.toml cannot be written afterwards", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			server := &roleServer{verifier: before, takes: tc.takes, answers: tc.answers}
			db := sql.OpenDB(server)
			defer db.Close()
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(settings.DeepCopy()).Build()
			writes := 0
			c := newInClusterNodeControl(interceptor.NewClient(cl, interceptor.Funcs{
				Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					writes++
					if writes > 1 && !tc.saves {
						return errors.New("the Kubernetes API does not answer")
					}
					return cl.Update(ctx, obj, opts...)
				},
			}), ns, nil)
			c.db, c.loginDB = db, server.login
			t.Logf("rotation: %v", c.rotateDBPassword(ctx, io.Discard))

			restarted := newInClusterNodeControl(cl, ns, nil)
			restarted.loginDB = server.login
			if _, err := restarted.settleDBPassword(ctx, io.Discard); err != nil {
				t.Fatal(err)
			}
			cfg, _, err := restarted.loadClusterConfig(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := server.login(ctx, cfg.Database.URL); err != nil {
				t.Errorf("login with the URL in felis.toml: %v", err)
			}
		})
	}
}
