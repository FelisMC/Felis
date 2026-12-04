package api

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	accessJWKSCacheTTL        = 15 * time.Minute
	accessJWKSRefreshCooldown = 30 * time.Second
	accessJWTClockSkewSec     = 30
	accessJWTMaxFutureIATSec  = 60
	accessJWKSFetchTimeout    = 10 * time.Second
	maxJWKSPayloadBytes       = 1 << 20
	minRSAModulusBytes        = 256
)

// AccessJWTVerifier validates Cloudflare Access edge assertions presented to the operator console.
type AccessJWTVerifier interface {
	Verify(ctx context.Context, token string) error
}

// CloudflareAccessVerifier verifies Cf-Access-Jwt-Assertion RS256 signatures against Cloudflare Access JWKS.
type CloudflareAccessVerifier struct {
	TeamDomain string
	Audience   string
	CertsURL   string
	Client     *http.Client
	Now        func() time.Time

	fetchMu    sync.Mutex
	mu         sync.RWMutex
	keys       map[string]*rsa.PublicKey
	fetchedAt  time.Time
	refreshTry time.Time
}

func NewCloudflareAccessVerifier(teamDomain, audience string) *CloudflareAccessVerifier {
	host := strings.TrimSuffix(strings.TrimSpace(teamDomain), "/")
	return &CloudflareAccessVerifier{
		TeamDomain: host,
		Audience:   strings.TrimSpace(audience),
		CertsURL:   "https://" + host + "/cdn-cgi/access/certs",
	}
}

func (v *CloudflareAccessVerifier) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

func (v *CloudflareAccessVerifier) Verify(ctx context.Context, token string) error {
	if v == nil {
		return errors.New("access verifier is not configured")
	}
	host := strings.TrimSuffix(strings.TrimSpace(v.TeamDomain), "/")
	aud := strings.TrimSpace(v.Audience)
	if host == "" || aud == "" {
		return errors.New("access team domain and audience are required")
	}
	expectedIssuer := "https://" + host
	now := v.now()
	return verifyRS256AccessJWT(token, expectedIssuer, aud, now, func(kid string) (*rsa.PublicKey, error) {
		return v.lookupKey(ctx, kid, now)
	})
}

func (v *CloudflareAccessVerifier) lookupKey(ctx context.Context, kid string, now time.Time) (*rsa.PublicKey, error) {
	v.mu.RLock()
	cacheValid := v.keys != nil && !v.fetchedAt.IsZero() && now.Sub(v.fetchedAt) < accessJWKSCacheTTL
	pub := v.keys[kid]
	cooldownActive := !v.refreshTry.IsZero() && now.Sub(v.refreshTry) < accessJWKSRefreshCooldown
	v.mu.RUnlock()

	if cacheValid && pub != nil {
		return pub, nil
	}
	if cacheValid && cooldownActive {
		return nil, fmt.Errorf("unknown signing key %q", kid)
	}

	keys, err := v.refreshKeys(ctx, kid, now)
	if err != nil {
		return nil, err
	}
	pub = keys[kid]
	if pub == nil {
		return nil, fmt.Errorf("unknown signing key %q", kid)
	}
	return pub, nil
}

func (v *CloudflareAccessVerifier) refreshKeys(ctx context.Context, kid string, now time.Time) (map[string]*rsa.PublicKey, error) {
	v.fetchMu.Lock()
	defer v.fetchMu.Unlock()

	v.mu.RLock()
	cacheValid := v.keys != nil && !v.fetchedAt.IsZero() && now.Sub(v.fetchedAt) < accessJWKSCacheTTL
	existing := v.keys
	cooldownActive := !v.refreshTry.IsZero() && now.Sub(v.refreshTry) < accessJWKSRefreshCooldown
	v.mu.RUnlock()

	if cacheValid && (existing[kid] != nil || cooldownActive) {
		return existing, nil
	}

	keys, err := v.fetchJWKS(ctx)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.refreshTry = v.now()
	if err != nil {
		return nil, err
	}
	v.keys = keys
	v.fetchedAt = v.refreshTry
	return keys, nil
}

func (v *CloudflareAccessVerifier) fetchJWKS(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	endpoint := strings.TrimSpace(v.CertsURL)
	if endpoint == "" {
		endpoint = "https://" + strings.TrimSuffix(strings.TrimSpace(v.TeamDomain), "/") + "/cdn-cgi/access/certs"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build access JWKS request: %w", err)
	}
	client := v.Client
	if client == nil {
		client = &http.Client{Timeout: accessJWKSFetchTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch access JWKS: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch access JWKS: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSPayloadBytes))
	if err != nil {
		return nil, fmt.Errorf("read access JWKS: %w", err)
	}
	return parseAccessJWKS(body)
}

type accessJWKSet struct {
	Keys []accessJWK `json:"keys"`
}

type accessJWK struct {
	Kty string `json:"kty"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func parseAccessJWKS(raw []byte) (map[string]*rsa.PublicKey, error) {
	var set accessJWKSet
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, fmt.Errorf("decode access JWKS: %w", err)
	}
	out := make(map[string]*rsa.PublicKey, len(set.Keys))
	for _, k := range set.Keys {
		if k.Kid == "" || k.Kty != "RSA" {
			continue
		}
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		if k.Alg != "" && k.Alg != "RS256" {
			continue
		}
		if pub, err := parseRSAPublicKeyJWK(k); err == nil {
			out[k.Kid] = pub
		}
	}
	if len(out) == 0 {
		return nil, errors.New("access JWKS contained no usable RS256 signing keys")
	}
	return out, nil
}

func parseRSAPublicKeyJWK(k accessJWK) (*rsa.PublicKey, error) {
	nBytes, err := decodeJWTBase64URL(k.N)
	if err != nil {
		return nil, err
	}
	eBytes, err := decodeJWTBase64URL(k.E)
	if err != nil || len(eBytes) == 0 || len(eBytes) > 8 {
		return nil, errors.New("invalid RSA exponent")
	}
	eVal := 0
	for _, b := range eBytes {
		eVal = (eVal << 8) | int(b)
	}
	if eVal < 3 || eVal%2 == 0 {
		return nil, errors.New("invalid RSA exponent value")
	}
	pub := &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: eVal}
	if pub.Size() < minRSAModulusBytes {
		return nil, errors.New("RSA signing key below 2048 bits")
	}
	return pub, nil
}

type accessJWTHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type jwtAudience []string

func (a *jwtAudience) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*a = []string{single}
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	*a = list
	return nil
}

type accessJWTClaims struct {
	Iss string      `json:"iss"`
	Aud jwtAudience `json:"aud"`
	Exp int64       `json:"exp"`
	Nbf int64       `json:"nbf"`
	Iat int64       `json:"iat"`
}

func verifyRS256AccessJWT(token, expectedIssuer, expectedAud string, now time.Time, lookupKey func(kid string) (*rsa.PublicKey, error)) error {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return errors.New("malformed access JWT")
	}
	hdrBytes, err := decodeJWTBase64URL(parts[0])
	if err != nil {
		return fmt.Errorf("decode access JWT header: %w", err)
	}
	var hdr accessJWTHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return fmt.Errorf("parse access JWT header: %w", err)
	}
	if hdr.Alg != "RS256" || hdr.Kid == "" {
		return errors.New("unsupported access JWT algorithm or key id")
	}

	claimBytes, err := decodeJWTBase64URL(parts[1])
	if err != nil {
		return fmt.Errorf("decode access JWT claims: %w", err)
	}
	var claims accessJWTClaims
	if err := json.Unmarshal(claimBytes, &claims); err != nil {
		return fmt.Errorf("parse access JWT claims: %w", err)
	}
	if err := validateAccessJWTClaims(claims, expectedIssuer, expectedAud, now.Unix()); err != nil {
		return err
	}

	sig, err := decodeJWTBase64URL(parts[2])
	if err != nil {
		return fmt.Errorf("decode access JWT signature: %w", err)
	}
	pub, err := lookupKey(hdr.Kid)
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		return fmt.Errorf("verify access JWT signature: %w", err)
	}
	return nil
}

func validateAccessJWTClaims(claims accessJWTClaims, expectedIssuer, expectedAud string, nowUnix int64) error {
	if !strings.EqualFold(strings.TrimSuffix(claims.Iss, "/"), strings.TrimSuffix(expectedIssuer, "/")) {
		return errors.New("access JWT issuer mismatch")
	}
	if !slices.Contains(claims.Aud, expectedAud) {
		return errors.New("access JWT audience mismatch")
	}
	if claims.Exp <= 0 || nowUnix > claims.Exp+accessJWTClockSkewSec {
		return errors.New("access JWT expired")
	}
	if claims.Nbf != 0 && nowUnix+accessJWTClockSkewSec < claims.Nbf {
		return errors.New("access JWT not yet valid")
	}
	if claims.Iat != 0 && claims.Iat > nowUnix+accessJWTMaxFutureIATSec {
		return errors.New("access JWT issued in the future")
	}
	return nil
}

func decodeJWTBase64URL(seg string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(seg, "="))
}
