//
//  Copyright 2026 The InfiniFlow Authors. All Rights Reserved.
//
//  Licensed under the Apache License, Version 2.0 (the "License");
//  you may not use this file except in compliance with the License.
//  You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
//  Unless required by applicable law or agreed to in writing, software
//  distributed under the License is distributed on an "AS IS" BASIS,
//  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
//  See the License for the specific language governing permissions and
//  limitations under the License.
//

package common

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Signing in to SoMark in the browser: the client asks for an approval page,
// the user approves it on SoMark, and the client trades its device code for
// tokens. A SoMark instance then stores a reference to that session in place of
// an API key.

// SoMarkSessionPrefix marks a stored credential that is a sign-in session and
// not an API key.
const SoMarkSessionPrefix = "somark-session:"

const (
	soMarkDefaultClientID    = "somark-ragflow"
	soMarkDeviceLabel        = "RAGFlow"
	soMarkRequestsPath       = "/api/v2/integration_auth/requests"
	soMarkTokenPath          = "/api/v2/integration_auth/token"
	soMarkRefreshPath        = "/api/v2/integration_auth/refresh"
	soMarkCallbackPath       = "/api/v1/somark/oauth/callback"
	soMarkSessionLifetime    = 30 * 24 * time.Hour
	soMarkDefaultAccessTTL   = 15 * time.Minute
	soMarkDefaultApprovalTTL = 10 * time.Minute
)

var (
	// ErrSoMarkPending means the user has not decided on the approval page yet.
	ErrSoMarkPending = errors.New("SoMark authorization is pending")
	// ErrSoMarkDenied means the user cancelled on the approval page.
	ErrSoMarkDenied = errors.New("SoMark authorization was cancelled")
	// ErrSoMarkExpired means the approval page expired or was already used.
	ErrSoMarkExpired = errors.New("SoMark authorization request expired")
	// ErrSoMarkSignInAgain means the session cannot be renewed any more.
	ErrSoMarkSignInAgain = errors.New("the SoMark sign-in is no longer valid; sign in to SoMark again in the model provider settings")
)

// SoMarkSessionToken returns the access token of a sign-in session, renewing it
// when needed. requestURL is where the token is about to be sent. The DAO layer
// sets it: sessions live in the database.
var SoMarkSessionToken func(ctx context.Context, sessionID, requestURL string) (string, error)

// SoMarkFormKey is the value of the api_key form field for a credential: empty
// for a sign-in session, which travels in the Authorization header instead.
func SoMarkFormKey(credential string) string {
	if strings.HasPrefix(credential, SoMarkSessionPrefix) {
		return ""
	}
	return credential
}

// SoMarkAuthorize puts the session's bearer token on a request. An API key is
// left to the api_key form field.
func SoMarkAuthorize(ctx context.Context, req *http.Request, credential string) error {
	sessionID, isSession := strings.CutPrefix(credential, SoMarkSessionPrefix)
	if !isSession {
		return nil
	}
	if SoMarkSessionToken == nil {
		return fmt.Errorf("SoMark sign-in sessions are not available in this process")
	}
	token, err := SoMarkSessionToken(ctx, sessionID, req.URL.String())
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

// SoMarkSite is one SoMark deployment: where users sign in and where documents
// are parsed.
type SoMarkSite struct {
	AuthOrigin string
	APIBase    string
}

// SoMarkSiteFor returns the site "cn" (somark.cn, mainland China) or "global"
// (somark.ai, outside mainland China; "ai" means the same). SOMARK_AUTH_ORIGIN together with
// SOMARK_API_BASE_URL points both at a test deployment.
func SoMarkSiteFor(name string) (SoMarkSite, error) {
	origin := strings.TrimRight(strings.TrimSpace(GetEnv(EnvSOMarkAuthOrigin)), "/")
	apiBase := strings.TrimRight(strings.TrimSpace(GetEnv(EnvSOMarkAPIBaseURL)), "/")
	if origin != "" && apiBase != "" {
		return SoMarkSite{AuthOrigin: origin, APIBase: apiBase}, nil
	}
	switch name {
	case "", "cn":
		return SoMarkSite{AuthOrigin: "https://somark.cn", APIBase: "https://somark.cn/api/v1"}, nil
	case "global", "ai":
		return SoMarkSite{AuthOrigin: "https://somark.ai", APIBase: "https://somark.ai/api/v1"}, nil
	}
	return SoMarkSite{}, fmt.Errorf("unknown SoMark site %q", name)
}

// SoMarkSetPageRotate adds the page rotation switch to a feature_config. SoMark's
// own service gets it even when off, as it may rotate by default. A private
// deployment may be too old to know the switch, so it only gets one that is on.
func SoMarkSetPageRotate(features map[string]any, address string, on bool) {
	hosted := false
	for _, name := range []string{"cn", "global"} {
		if site, err := SoMarkSiteFor(name); err == nil && SoMarkSameOrigin(address, site.APIBase) {
			hosted = true
		}
	}
	if on || hosted {
		features["enable_page_rotate"] = on
	}
}

// SoMarkClientID is the client this server signs in as.
func SoMarkClientID() string {
	if id := strings.TrimSpace(GetEnv(EnvSOMarkClientID)); id != "" {
		return id
	}
	return soMarkDefaultClientID
}

// SoMarkCallbackURL is where the approval page should send the browser back to,
// for RAGFlow opened at pageOrigin. It is "" when SoMark would refuse the
// address (plain http on anything but this machine); the page then only polls.
func SoMarkCallbackURL(pageOrigin string) string {
	parsed, err := url.Parse(strings.TrimSpace(pageOrigin))
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	host := parsed.Hostname()
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && (host == "localhost" || host == "127.0.0.1")) {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host + soMarkCallbackPath
}

// SoMarkApproval is a sign-in waiting for the user.
type SoMarkApproval struct {
	DeviceCode       string
	PageURL          string
	VerificationCode string
	ExpiresIn        time.Duration
	Interval         time.Duration
}

// SoMarkTokens is what an approved or renewed sign-in gives.
type SoMarkTokens struct {
	AccessToken      string
	RefreshToken     string
	APIBase          string
	ProjectName      string
	AccessExpiresAt  time.Time
	SessionExpiresAt time.Time
}

type soMarkAuthAnswer struct {
	status int
	code   int
	reason string
	msg    string
	data   struct {
		Status           string `json:"status"`
		VerificationURI  string `json:"verification_uri"`
		VerificationCode string `json:"verification_code"`
		DeviceCode       string `json:"device_code"`
		ExpiresIn        int    `json:"expires_in"`
		Interval         int    `json:"interval"`
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		BaseURL          string `json:"base_url"`
		SessionExpiresAt string `json:"session_expires_at"`
		ProjectName      string `json:"project_name"`
		Project          struct {
			Name string `json:"name"`
		} `json:"project"`
	}
}

func soMarkAuthPost(ctx context.Context, client *http.Client, endpoint string, body map[string]string) (soMarkAuthAnswer, error) {
	var answer soMarkAuthAnswer
	raw, err := json.Marshal(body)
	if err != nil {
		return answer, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return answer, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return answer, fmt.Errorf("SoMark sign-in service unreachable: %w", err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return answer, fmt.Errorf("SoMark sign-in service: read response: %w", err)
	}
	refusal := NewSoMarkError(resp.StatusCode, payload)
	answer.status, answer.code, answer.reason, answer.msg = resp.StatusCode, refusal.Code, refusal.Reason, refusal.Message
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(payload, &envelope) == nil && len(envelope.Data) > 0 {
		_ = json.Unmarshal(envelope.Data, &answer.data)
	}
	return answer, nil
}

func (a soMarkAuthAnswer) ok() bool { return a.status == http.StatusOK && a.code == 0 }

// describe is for errors about an answer that was refused. It never includes
// the data block, which may hold tokens.
func (a soMarkAuthAnswer) describe() string {
	text := fmt.Sprintf("HTTP %d", a.status)
	if a.reason != "" {
		text += ", reason=" + a.reason
	}
	if a.msg != "" && len(a.msg) <= 200 {
		text += ": " + a.msg
	}
	return text
}

// SoMarkStartSignIn asks for an approval page. With a redirectURI the page
// sends the browser back there; a SoMark deployment that does not take one is
// asked again without it.
func SoMarkStartSignIn(ctx context.Context, client *http.Client, site SoMarkSite, redirectURI, state string) (*SoMarkApproval, error) {
	body := map[string]string{
		"client_id":          SoMarkClientID(),
		"authorization_mode": "project",
		"device_label":       soMarkDeviceLabel,
	}
	if redirectURI != "" {
		body["redirect_uri"], body["state"] = redirectURI, state
	}
	answer, err := soMarkAuthPost(ctx, client, site.AuthOrigin+soMarkRequestsPath, body)
	if err != nil {
		return nil, err
	}
	if answer.status == http.StatusBadRequest && redirectURI != "" {
		delete(body, "redirect_uri")
		delete(body, "state")
		if answer, err = soMarkAuthPost(ctx, client, site.AuthOrigin+soMarkRequestsPath, body); err != nil {
			return nil, err
		}
	}
	if !answer.ok() {
		return nil, fmt.Errorf("SoMark refused the sign-in (%s)", answer.describe())
	}
	data := answer.data
	if data.DeviceCode == "" || !soMarkSameSite(data.VerificationURI, site.AuthOrigin) {
		return nil, fmt.Errorf("SoMark sign-in service returned an unexpected answer")
	}
	approval := &SoMarkApproval{
		DeviceCode:       data.DeviceCode,
		PageURL:          data.VerificationURI,
		VerificationCode: data.VerificationCode,
		ExpiresIn:        time.Duration(data.ExpiresIn) * time.Second,
		Interval:         time.Duration(data.Interval) * time.Second,
	}
	if approval.ExpiresIn <= 0 {
		approval.ExpiresIn = soMarkDefaultApprovalTTL
	}
	if approval.Interval < 2*time.Second {
		approval.Interval = 2 * time.Second
	}
	return approval, nil
}

// The approval page must be on the site the sign-in started from.
func soMarkSameSite(page, origin string) bool {
	p, errPage := url.Parse(page)
	o, errOrigin := url.Parse(origin)
	return errPage == nil && errOrigin == nil && p.Host != "" && p.User == nil &&
		strings.EqualFold(p.Scheme, o.Scheme) && strings.EqualFold(p.Hostname(), o.Hostname())
}

// SoMarkRedeem trades a device code for tokens. ErrSoMarkPending means ask
// again later.
func SoMarkRedeem(ctx context.Context, client *http.Client, site SoMarkSite, deviceCode string) (*SoMarkTokens, error) {
	answer, err := soMarkAuthPost(ctx, client, site.AuthOrigin+soMarkTokenPath, map[string]string{
		"client_id": SoMarkClientID(), "device_code": deviceCode,
	})
	if err != nil {
		// The answer may be lost, not the approval: ask again.
		return nil, fmt.Errorf("%w: %w", ErrSoMarkPending, err)
	}
	switch {
	case answer.status == http.StatusForbidden || answer.reason == "access_denied":
		return nil, ErrSoMarkDenied
	case answer.status == http.StatusNotFound || answer.status == http.StatusConflict ||
		answer.status == http.StatusGone || answer.reason == "expired_token":
		return nil, ErrSoMarkExpired
	case answer.status == http.StatusTooManyRequests || answer.status >= http.StatusInternalServerError,
		answer.ok() && answer.data.Status == "pending":
		return nil, ErrSoMarkPending
	case !answer.ok():
		return nil, fmt.Errorf("SoMark refused the sign-in (%s)", answer.describe())
	}
	return soMarkTokens(answer, site.APIBase)
}

// SoMarkRefresh renews the tokens of a session. ErrSoMarkSignInAgain means the
// session is over; other errors may pass.
func SoMarkRefresh(ctx context.Context, client *http.Client, authOrigin, clientID, refreshToken string) (*SoMarkTokens, error) {
	body := map[string]string{"client_id": clientID, "refresh_token": refreshToken}
	answer, err := soMarkAuthPost(ctx, client, authOrigin+soMarkRefreshPath, body)
	if err == nil && answer.status == http.StatusConflict && answer.reason == "refresh_conflict" {
		answer, err = soMarkAuthPost(ctx, client, authOrigin+soMarkRefreshPath, body)
	}
	if err != nil {
		return nil, err
	}
	switch {
	case answer.status == http.StatusTooManyRequests || answer.status >= http.StatusInternalServerError,
		answer.reason == "client_disabled" || answer.reason == "refresh_conflict":
		return nil, fmt.Errorf("could not renew the SoMark sign-in (%s)", answer.describe())
	case !answer.ok():
		return nil, fmt.Errorf("%w (%s)", ErrSoMarkSignInAgain, answer.describe())
	}
	return soMarkTokens(answer, "")
}

func soMarkTokens(answer soMarkAuthAnswer, siteAPIBase string) (*SoMarkTokens, error) {
	data := answer.data
	if data.AccessToken == "" || data.RefreshToken == "" {
		return nil, fmt.Errorf("SoMark sign-in service returned no tokens")
	}
	ttl := time.Duration(data.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = soMarkDefaultAccessTTL
	}
	tokens := &SoMarkTokens{
		AccessToken:      data.AccessToken,
		RefreshToken:     data.RefreshToken,
		APIBase:          strings.TrimRight(data.BaseURL, "/"),
		ProjectName:      data.Project.Name,
		AccessExpiresAt:  time.Now().Add(ttl),
		SessionExpiresAt: time.Now().Add(soMarkSessionLifetime),
	}
	if tokens.ProjectName == "" {
		tokens.ProjectName = data.ProjectName
	}
	if expires, err := time.Parse(time.RFC3339, data.SessionExpiresAt); err == nil {
		tokens.SessionExpiresAt = expires
	}
	// The token is only ever sent to the site that issued it: an address the
	// answer names elsewhere is ignored.
	if siteAPIBase != "" && !SoMarkSameOrigin(tokens.APIBase, siteAPIBase) {
		tokens.APIBase = siteAPIBase
	}
	return tokens, nil
}

// SoMarkSameOrigin reports whether two addresses share scheme, host and port.
func SoMarkSameOrigin(left, right string) bool {
	l, errLeft := url.Parse(left)
	r, errRight := url.Parse(right)
	return errLeft == nil && errRight == nil && l.Host != "" && l.User == nil &&
		strings.EqualFold(l.Scheme, r.Scheme) && strings.EqualFold(l.Host, r.Host)
}
