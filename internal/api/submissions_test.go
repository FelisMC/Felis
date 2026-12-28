package api

import (
	"context"
	"net/http"
	"testing"

	"felis.lolicon.best/internal/submit"
)

type recordingSubmissions struct {
	SubmissionService
	submitters []string
}

func (s *recordingSubmissions) Create(_ context.Context, req submit.CreateRequest) (*submit.Submission, error) {
	s.submitters = append(s.submitters, req.SubmittedBy)
	return &submit.Submission{ID: "sub-1", SubmittedBy: req.SubmittedBy, DisplayName: req.DisplayName}, nil
}

func TestMemberSubmissionsOffAdmitsOnlyAdmins(t *testing.T) {
	member := &Principal{UserID: "u-member", Role: "user"}
	adminWithoutAccess := &Principal{UserID: "u-admin", Role: "admin", EmailVerified: true}
	admin := &Principal{UserID: "u-admin", Role: "admin", ViaAdminAccess: true, EmailVerified: true}
	owner := &Principal{UserID: "u-owner", Role: "owner", ViaAdminAccess: true, EmailVerified: true}
	cases := []struct {
		name         string
		p            *Principal
		customImages bool
		members      bool
		want         int
	}{
		{"member while members may submit", member, true, true, http.StatusCreated},
		{"member while members may not submit", member, true, false, http.StatusForbidden},
		{"admin without admin access", adminWithoutAccess, true, false, http.StatusForbidden},
		{"admin while members may not submit", admin, true, false, http.StatusCreated},
		{"owner while members may not submit", owner, true, false, http.StatusCreated},
		{"admin while custom images are off", admin, false, false, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &recordingSubmissions{}
			a := newTestAPI(newFakeRepo(), newFakeCluster())
			a.CustomImagesByDefault = tc.customImages
			a.AllowSubmissionsDefault = tc.members
			a.Submissions = svc
			a.External = staticExternal{p: tc.p}
			w := do(a.ExternalHandler(), "POST", "/api/v1/me/submissions", `{"display_name":"Forge"}`, jsonHeader)
			if w.Code != tc.want {
				t.Fatalf("code = %d body %s, want %d", w.Code, w.Body.String(), tc.want)
			}
			if tc.want == http.StatusCreated {
				return
			}
			if code := decodeErr(t, w); code != "feature_disabled" {
				t.Fatalf("error = %q, want feature_disabled", code)
			}
			if len(svc.submitters) != 0 {
				t.Fatalf("a refused caller created a submission: %v", svc.submitters)
			}
		})
	}
}
