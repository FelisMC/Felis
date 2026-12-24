package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"felis.lolicon.best/internal/mailsettings"
)

type acceptingRelay struct{ captureMailer }

func (*acceptingRelay) Ping(context.Context) error { return nil }

func TestStaleMailSettingsPageKeepsReplacedPassword(t *testing.T) {
	repo := newFakeRepo()
	a := newTestAPI(repo, newFakeCluster())
	a.External = staticExternal{p: &Principal{UserID: "owner", Role: "owner", ViaAdminAccess: true}}
	a.MailSettings = &MailSettings{Repo: repo, NewMailer: func(mailsettings.Settings) OTPMailer { return &acceptingRelay{} }}
	save := func(revision, from, password string) string {
		t.Helper()
		body := fmt.Sprintf(`{"host":"smtp.example.com","port":587,"from":%q,"username":"felis","require_tls":true,"max_per_hour":0,"revision":%q%s}`, from, revision, password)
		w := do(a.ExternalHandler(), "PUT", "/api/v1/settings/smtp", body, jsonHeader)
		var view struct {
			Revision string `json:"revision"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &view); w.Code != http.StatusOK || err != nil {
			t.Fatalf("save = %d %s", w.Code, w.Body)
		}
		return view.Revision
	}

	opened := save("", "old@example.com", `,"password":"first"`)
	save(opened, "old@example.com", `,"password":"second"`)
	save(opened, "new@example.com", "")

	stored, err := mailsettings.Parse(repo.settings[mailsettings.Key])
	if err != nil || stored == nil {
		t.Fatalf("stored relay = %v, %v", stored, err)
	}
	if stored.Password != "second" || stored.From != "new@example.com" {
		t.Fatalf("stored password %q and sender %q", stored.Password, stored.From)
	}
}
