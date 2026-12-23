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
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.uber.org/zap"
)

// The SoMark request handling shared by the DeepDoc parser path and the SoMark
// model driver: task submission with retries, and the meaning of a refusal.

const (
	// SoMarkSubmitRetryBudget bounds the time one submission spends retrying.
	SoMarkSubmitRetryBudget = 3 * time.Minute
	// maxSoMarkSubmitFailures caps consecutive failures that are not rate
	// limits, so that a broken endpoint does not use up the whole budget.
	maxSoMarkSubmitFailures = 5
	maxSoMarkRetryDelay     = 10 * time.Second
	maxSoMarkErrorMessage   = 1024
)

// SoMarkRetryDelay is the wait before the first retry; it doubles up to 10s.
// It is a variable only so tests can shorten it.
var SoMarkRetryDelay = time.Second

// SoMarkOXRBaseURL is the OXR Free API: SoMark's service without an account,
// for small files. It is a variable only so tests can use a server of their own.
var SoMarkOXRBaseURL = "https://free-oxr.somark.cn/api/v1"

// SoMarkIsOXR reports whether address is on the host of the OXR Free API.
func SoMarkIsOXR(address string) bool {
	configured, err := url.Parse(strings.TrimSpace(address))
	oxr, oxrErr := url.Parse(SoMarkOXRBaseURL)
	return err == nil && oxrErr == nil && strings.EqualFold(configured.Hostname(), oxr.Hostname())
}

// SoMarkEndpoint returns the address and credential to send requests with. The
// OXR Free API takes no credential, so one configured with it is dropped.
func SoMarkEndpoint(baseURL, credential string) (string, string) {
	if SoMarkIsOXR(baseURL) {
		return SoMarkOXRBaseURL, ""
	}
	return baseURL, credential
}

// SoMarkError is a request SoMark answered with a refusal or a failure.
type SoMarkError struct {
	Status int    // HTTP status
	Code   int    // business code, 0 when the answer carries none
	Reason string // data.reason, the stable cause of a 401 or 403
	// Message is the server's own text. It is localized, so Error leaves it
	// out; callers that want it add it themselves.
	Message string
}

func (e *SoMarkError) Error() string {
	var details []string
	if e.Status != 0 && e.Status != http.StatusOK {
		details = append(details, fmt.Sprintf("HTTP %d", e.Status))
	}
	if e.Code != 0 {
		details = append(details, fmt.Sprintf("provider error code=%d", e.Code))
	}
	if e.Reason != "" {
		details = append(details, "reason="+e.Reason)
	}
	verb := "rejected"
	if e.Status >= http.StatusInternalServerError {
		verb = "failed"
	}
	text := fmt.Sprintf("API request %s (%s)", verb, strings.Join(details, ", "))
	if hint := SoMarkHint(e.Status, e.Code, e.Reason); hint != "" {
		text += ": " + hint
	}
	return text
}

func (e *SoMarkError) rateLimited() bool {
	return e.Status == http.StatusTooManyRequests || e.Code == 1101 || e.Code == 1124
}

func (e *SoMarkError) retryable() bool {
	switch e.Status {
	case http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return e.rateLimited()
}

// SoMarkHint says what the user can do about a refusal, or "" when there is
// nothing to add. The reason is more precise than the code, so it wins.
func SoMarkHint(status, code int, reason string) string {
	switch reason {
	case "key_without_project":
		return "the API key is not bound to a project; choose one for it in the SoMark workbench"
	case "project_unavailable":
		return "the project of the API key is no longer available; use another API key"
	case "multiple_credentials":
		return "a request can carry only one credential"
	case "invalid_token":
		return "the credential was rejected; check the SoMark API key, or sign in to SoMark again"
	}
	switch code {
	case 1101:
		return "SoMark is busy (rate limit); retry later"
	case 1124:
		return "SoMark is busy (concurrency limit); retry later"
	case 1102:
		return "parsing timed out on the server"
	case 1104:
		return "unsupported file type"
	case 1105, 1106, 1133:
		return "invalid parameter or unknown task"
	case 1107:
		return "invalid or missing API key; check the SoMark API key"
	case 1108, 1123:
		return "insufficient page balance; top up in the SoMark workbench"
	case 1118, 1132:
		return "file too large"
	case 1137:
		return "parsing failed"
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "the credential was rejected; check the SoMark API key"
	case http.StatusTooManyRequests:
		return "SoMark is busy (rate limit); retry later"
	}
	return ""
}

// NewSoMarkError reads a refusal from a response. A body that is not JSON is
// kept as the message.
func NewSoMarkError(status int, body []byte) *SoMarkError {
	e := &SoMarkError{Status: status}
	var payload struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Reason  string          `json:"reason"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		e.Message = strings.TrimSpace(string(body))
		if len(e.Message) > maxSoMarkErrorMessage {
			e.Message = e.Message[:maxSoMarkErrorMessage] + "..."
		}
		return e
	}
	e.Code, e.Message, e.Reason = payload.Code, payload.Message, payload.Reason
	var data struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal(payload.Data, &data) == nil && data.Reason != "" {
		e.Reason = data.Reason
	}
	return e
}

// SoMarkSubmitTask posts a parse submission and returns the task id. Rate
// limits, HTTP 429/5xx and transport failures are retried until budget runs
// out; a zero budget sends it once. Every attempt carries the same
// Idempotency-Key, so a retry never creates a second task or charges twice.
// credential is the instance's API key or sign-in session; an API key must
// already be in body.
func SoMarkSubmitTask(ctx context.Context, client *http.Client, submitURL, contentType string, body []byte, budget time.Duration, credential string) (string, error) {
	// The client refuses a blocked address on every attempt: find out once.
	if _, _, err := AssertURLSafe(submitURL); err != nil {
		return "", err
	}
	key, err := soMarkIdempotencyKey()
	if err != nil {
		return "", err
	}
	deadline := time.Now().Add(budget)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	delay := SoMarkRetryDelay
	failures := 0
	for attempt := 1; ; attempt++ {
		taskID, retry, err := soMarkSubmitOnce(ctx, client, submitURL, contentType, key, credential, body)
		if err == nil {
			return taskID, nil
		}
		if retry == soMarkNoRetry || ctx.Err() != nil {
			return "", err
		}
		if retry == soMarkRetryRateLimit {
			failures = 0
		} else if failures++; failures >= maxSoMarkSubmitFailures {
			return "", err
		}
		// Jitter keeps concurrent ingestion tasks from retrying in step.
		wait := delay + time.Duration(mathrand.Int64N(int64(delay)/2+1))
		if time.Now().Add(wait).After(deadline) {
			return "", err
		}
		Warn("somark submit: retrying", zap.Int("attempt", attempt), zap.Duration("wait", wait), zap.Error(err))
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("%w (last attempt: %w)", ctx.Err(), err)
		case <-time.After(wait):
		}
		delay = min(delay*2, maxSoMarkRetryDelay)
	}
}

type soMarkRetry int

const (
	soMarkNoRetry soMarkRetry = iota
	soMarkRetryFailure
	soMarkRetryRateLimit
)

func soMarkSubmitOnce(ctx context.Context, client *http.Client, submitURL, contentType, key, credential string, body []byte) (string, soMarkRetry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, submitURL, bytes.NewReader(body))
	if err != nil {
		return "", soMarkNoRetry, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Idempotency-Key", key)
	if err := SoMarkAuthorize(ctx, req, credential); err != nil {
		if errors.Is(err, ErrSoMarkSignInAgain) {
			return "", soMarkNoRetry, err
		}
		return "", soMarkRetryFailure, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", soMarkRetryFailure, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", soMarkRetryFailure, fmt.Errorf("read response: %w", err)
	}

	var payload struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	decodeErr := json.Unmarshal(raw, &payload)
	succeeded := resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices
	if !succeeded || (decodeErr == nil && payload.Code != 0) {
		refusal := NewSoMarkError(resp.StatusCode, raw)
		switch {
		case refusal.rateLimited():
			return "", soMarkRetryRateLimit, refusal
		case refusal.retryable():
			return "", soMarkRetryFailure, refusal
		}
		return "", soMarkNoRetry, refusal
	}
	if decodeErr != nil {
		return "", soMarkNoRetry, fmt.Errorf("decode response: %w", decodeErr)
	}

	// The task id is data.task_id, or data itself.
	var data struct {
		TaskID string `json:"task_id"`
	}
	var taskID string
	if json.Unmarshal(payload.Data, &data) == nil && data.TaskID != "" {
		taskID = data.TaskID
	} else {
		_ = json.Unmarshal(payload.Data, &taskID)
	}
	if taskID = strings.TrimSpace(taskID); taskID == "" {
		return "", soMarkNoRetry, fmt.Errorf("no task_id in the response")
	}
	return taskID, soMarkNoRetry, nil
}

// soMarkIdempotencyKey returns 32 characters of [0-9a-f], within the 16-64
// [A-Za-z0-9_-] the API accepts.
func soMarkIdempotencyKey() (string, error) {
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", fmt.Errorf("idempotency key: %w", err)
	}
	return hex.EncodeToString(key[:]), nil
}
