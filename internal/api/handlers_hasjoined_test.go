package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// seedPremiumNames answers the Mojang name lookup from its cache.
func seedPremiumNames(t *testing.T, names map[string]bool) {
	t.Helper()
	premiumNames.Lock()
	defer premiumNames.Unlock()
	for name, taken := range names {
		premiumNames.m[strings.ToLower(name)] = premiumEntry{taken: taken, at: time.Now()}
	}
	t.Cleanup(func() {
		premiumNames.Lock()
		defer premiumNames.Unlock()
		for name := range names {
			delete(premiumNames.m, strings.ToLower(name))
		}
	})
}

// newSkinSiteAPI has the official source and a skin site that admits every role under the id "id-of-<role>".
func newSkinSiteAPI(t *testing.T) (*API, *fakeRepo) {
	t.Helper()
	mojang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(mojang.Close)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("username")
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "id-of-" + name, "name": name})
	}))
	t.Cleanup(site.Close)
	repo := newFakeRepo()
	api := newTestAPI(repo, newFakeCluster())
	api.AuthSources = []AuthSource{
		{Tag: "mojang", URL: mojang.URL, Identity: true},
		{Tag: "skins", Prefix: "LS", URL: site.URL},
	}
	return api, repo
}

func joinAs(api *API, role string) *httptest.ResponseRecorder {
	return do(api.InternalHandler(), "GET", "/session/minecraft/hasJoined?serverId=s&username="+role, "", nil)
}

func joinedName(t *testing.T, api *API, role string) string {
	t.Helper()
	w := joinAs(api, role)
	var p sessionProfile
	if err := json.Unmarshal(w.Body.Bytes(), &p); w.Code != http.StatusOK || err != nil {
		t.Fatalf("join of %s = %d %s (%v)", role, w.Code, w.Body, err)
	}
	return p.Name
}

func TestThirdPartyPlayersNeverShareAnInGameName(t *testing.T) {
	seedPremiumNames(t, map[string]bool{
		"Victim": true, "LS_Victim": false, "LS_LS_Victim": false,
		"BuilderOfWorlds1": true, "BuilderOfWorlds2": true, "LS_BuilderOfWorl": false,
	})
	cases := []struct {
		name          string
		first, second string
		secondGets    string
	}{
		{"a role spelled like a prefixed name joins first", "LS_Victim", "Victim", "LS_Victim"},
		{"two long names are cut to the same text", "BuilderOfWorlds1", "BuilderOfWorlds2", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api, _ := newSkinSiteAPI(t)
			first, second := joinedName(t, api, tc.first), joinedName(t, api, tc.second)
			if strings.EqualFold(first, second) {
				t.Fatalf("%s and %s both play as %q", tc.first, tc.second, first)
			}
			if tc.secondGets != "" && second != tc.secondGets {
				t.Fatalf("%s plays as %q, want its prefixed name %q", tc.second, second, tc.secondGets)
			}
			if again := joinedName(t, api, tc.first); again != first {
				t.Fatalf("%s plays as %q after %q", tc.first, again, first)
			}
			if len(second) > mcUsernameMax || !mcUsernameRe.MatchString(second) {
				t.Fatalf("%q is no valid in-game name", second)
			}
		})
	}
}

type holdersUnreadable struct{ *fakeRepo }

func (holdersUnreadable) HoldsThirdPartyName(context.Context, string, string) (bool, error) {
	return false, errors.New("connection reset")
}

func TestPlayerKeepsAPrefixedLookingNameWhenASourceIsAdded(t *testing.T) {
	seedPremiumNames(t, map[string]bool{
		"LS_Builder": false, "LS_LS_Builder": false, "LS_Official": true, "LS_LS_Official": false,
	})
	api, repo := newSkinSiteAPI(t)
	sources := api.AuthSources
	api.AuthSources = sources[1:]
	for _, role := range []string{"LS_Builder", "LS_Official"} {
		if got := joinedName(t, api, role); got != role {
			t.Fatalf("%s plays as %q with the skin site alone", role, got)
		}
	}
	api.AuthSources = sources

	api.Repo = holdersUnreadable{repo}
	if w := joinAs(api, "LS_Builder"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("join while the held names cannot be read = %d %s, want 503", w.Code, w.Body)
	}
	api.Repo = repo
	for role, want := range map[string]string{"LS_Builder": "LS_Builder", "LS_Official": "LS_LS_Official"} {
		if got := joinedName(t, api, role); got != want {
			t.Errorf("%s plays as %q after the official source was added, want %q", role, got, want)
		}
	}
}

func TestPlayerWithoutAFreeNameIsNotAdmitted(t *testing.T) {
	seedPremiumNames(t, map[string]bool{"Victim": true, "LS_Victim": false})
	api, repo := newSkinSiteAPI(t)
	id, err := canonicalProfileUUID(api.AuthSources[1], "id-of-Victim")
	if err != nil {
		t.Fatal(err)
	}
	repo.thirdPartyNames["holder-1"] = [3]string{"LS_Victim", "LS_Victim", "r"}
	repo.thirdPartyNames["holder-2"] = [3]string{"other", "LS_Victim_" + id.String()[:6], "r"}

	if w := joinAs(api, "Victim"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("join = %d %s, want 503: both names belong to other players", w.Code, w.Body)
	}
}

type unreachable struct{}

func (unreachable) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("unreachable")
}

func TestMojangOutageKeepsThePrefixedName(t *testing.T) {
	seedPremiumNames(t, map[string]bool{"KnownPremium": true})
	client := profileHTTPClient
	profileHTTPClient = &http.Client{Transport: unreachable{}}
	t.Cleanup(func() { profileHTTPClient = client })
	api, _ := newSkinSiteAPI(t)

	for role, want := range map[string]string{"KnownPremium": "LS_KnownPremium", "NeverAsked": "LS_NeverAsked"} {
		if got := joinedName(t, api, role); got != want {
			t.Errorf("%s plays as %q while Mojang is unreachable, want %q as with Mojang reachable", role, got, want)
		}
	}
}
