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

package models

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ragflow/internal/common"
)

func TestSoMarkVerifyOCRConnectionStopsAfterTaskAccepted(t *testing.T) {
	withSSRFBypass(t)
	var submitCalls, pollCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/parse/async":
			submitCalls++
			reader, err := r.MultipartReader()
			if err != nil {
				t.Errorf("MultipartReader: %v", err)
				return
			}
			var apiKey string
			for {
				part, err := reader.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Errorf("NextPart: %v", err)
					return
				}
				value, _ := io.ReadAll(part)
				if part.FormName() == "api_key" {
					apiKey = string(value)
				}
				if part.FormName() == "file" {
					probe, decodeErr := png.Decode(bytes.NewReader(value))
					if decodeErr != nil {
						t.Errorf("decode verification PNG: %v", decodeErr)
					} else if bounds := probe.Bounds(); bounds.Dx() != 1 || bounds.Dy() != 1 {
						t.Errorf("verification PNG bounds = %v, want 1x1", bounds)
					}
				}
			}
			if apiKey != "somark-test-key" {
				t.Errorf("api_key = %q, want configured key", apiKey)
			}
			_, _ = w.Write([]byte(`{"code":0,"message":"accepted","data":{"task_id":"task-verify"}}`))
		case "/api/v1/parse/async_check":
			pollCalls++
			// A 1x1 probe can legitimately fail parsing; model verification only
			// checks that SoMark accepted the authenticated submission.
			_, _ = w.Write([]byte(`{"code":0,"message":"查询成功","data":{"status":"FAILED"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	driver := NewSoMarkModel(
		map[string]string{"default": server.URL + "/api/v1"},
		URLSuffix{OCR: "parse/async", Tasks: "parse/async_check"},
	)
	apiKey := "somark-test-key"
	err := driver.VerifyOCRConnection(t.Context(), &APIConfig{ApiKey: &apiKey})
	if err != nil {
		t.Fatalf("VerifyOCRConnection: %v", err)
	}
	if submitCalls != 1 || pollCalls != 0 {
		t.Fatalf("submit/poll calls = %d/%d, want 1/0", submitCalls, pollCalls)
	}
}

func TestSoMarkVerifyOCRConnectionReturnsSubmitError(t *testing.T) {
	withSSRFBypass(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":1107,"message":"无效的API密钥"}`))
	}))
	defer server.Close()

	driver := NewSoMarkModel(
		map[string]string{"default": server.URL + "/api/v1"},
		URLSuffix{OCR: "parse/async", Tasks: "parse/async_check"},
	)
	apiKey := "bad-key"
	err := driver.VerifyOCRConnection(t.Context(), &APIConfig{ApiKey: &apiKey})
	if err == nil || err.Error() != "API request rejected (provider error code=1107): invalid or missing API key; check the SoMark API key" {
		t.Fatalf("VerifyOCRConnection error = %v, want normalized provider error", err)
	}
	if strings.Contains(err.Error(), "无效的API密钥") {
		t.Fatalf("VerifyOCRConnection error = %q, must not expose provider-specific localized text", err)
	}
}

func TestSoMarkVerifyOCRConnectionAcceptsStringTaskID(t *testing.T) {
	withSSRFBypass(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"message":"accepted","data":"task-verify"}`))
	}))
	defer server.Close()

	driver := NewSoMarkModel(
		map[string]string{"default": server.URL + "/api/v1"},
		URLSuffix{OCR: "parse/async", Tasks: "parse/async_check"},
	)
	apiKey := "somark-test-key"
	if err := driver.VerifyOCRConnection(t.Context(), &APIConfig{ApiKey: &apiKey}); err != nil {
		t.Fatalf("VerifyOCRConnection with string task_id: %v", err)
	}
}

func TestSoMarkPollFailureIgnoresGenericQuerySuccessMessage(t *testing.T) {
	withSSRFBypass(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/parse/async":
			_, _ = w.Write([]byte(`{"code":0,"data":{"task_id":"task-failed"}}`))
		case "/api/v1/parse/async_check":
			_, _ = w.Write([]byte(`{"code":0,"message":"查询成功","data":{"status":"FAILED"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	driver := NewSoMarkModel(
		map[string]string{"default": server.URL + "/api/v1"},
		URLSuffix{OCR: "parse/async", Tasks: "parse/async_check"},
	)
	apiKey := "somark-test-key"
	modelName := "SoMark-model"
	_, err := driver.OCRFile(t.Context(), &modelName, []byte("%PDF-1.4"), nil, &APIConfig{ApiKey: &apiKey}, nil, nil)
	if err == nil {
		t.Fatal("OCRFile error = nil, want failed task error")
	}
	if !strings.Contains(err.Error(), "task-failed") || !strings.Contains(err.Error(), "status=FAILED") {
		t.Fatalf("OCRFile error = %q, want task id and failed status", err)
	}
	if strings.Contains(err.Error(), "查询成功") {
		t.Fatalf("OCRFile error = %q, must not report generic query success as task failure reason", err)
	}
	if !strings.Contains(err.Error(), "no task error details") {
		t.Fatalf("OCRFile error = %q, want clear missing task-error details", err)
	}
}

func TestSoMarkPollFailureReturnsTaskErrorDetails(t *testing.T) {
	withSSRFBypass(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/parse/async":
			_, _ = w.Write([]byte(`{"code":0,"data":{"task_id":"task-failed"}}`))
		case "/api/v1/parse/async_check":
			_, _ = w.Write([]byte(`{"code":0,"message":"查询成功","data":{"status":"FAILED","error_message":"invalid API key"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	driver := NewSoMarkModel(
		map[string]string{"default": server.URL + "/api/v1"},
		URLSuffix{OCR: "parse/async", Tasks: "parse/async_check"},
	)
	apiKey := "somark-test-key"
	modelName := "SoMark-model"
	_, err := driver.OCRFile(t.Context(), &modelName, []byte("%PDF-1.4"), nil, &APIConfig{ApiKey: &apiKey}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "invalid API key") {
		t.Fatalf("OCRFile error = %v, want task error details", err)
	}
	if strings.Contains(err.Error(), "查询成功") {
		t.Fatalf("OCRFile error = %q, must not report generic query success as task failure reason", err)
	}
}

// soMarkPollDriver accepts one submission, then answers polls with replies in
// order, repeating the last. A reply with status 0 drops the connection.
func soMarkPollDriver(t *testing.T, replies ...soMarkPollReply) (driver *SoMarkModel, submits, polls *int) {
	t.Helper()
	withSSRFBypass(t)
	previous := soMarkDriverPollInterval
	soMarkDriverPollInterval = time.Millisecond
	t.Cleanup(func() { soMarkDriverPollInterval = previous })

	submits, polls = new(int), new(int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Path == "/api/v1/parse/async" {
			*submits++
			_, _ = w.Write([]byte(`{"code":0,"data":{"task_id":"task-poll"}}`))
			return
		}
		reply := replies[min(*polls, len(replies)-1)]
		*polls++
		if reply.status == 0 {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(reply.status)
		_, _ = w.Write([]byte(reply.body))
	}))
	t.Cleanup(server.Close)
	driver = NewSoMarkModel(
		map[string]string{"default": server.URL + "/api/v1"},
		URLSuffix{OCR: "parse/async", Tasks: "parse/async_check"},
	)
	return driver, submits, polls
}

type soMarkPollReply struct {
	status int
	body   string
}

func TestSoMarkPollRetries(t *testing.T) {
	done := soMarkPollReply{200, `{"code":0,"data":{"status":"SUCCESS","result":{"outputs":{"json":{"pages":[{"blocks":[{"type":"text","content":"parsed"}]}]}}}}}`}
	running := soMarkPollReply{200, `{"code":0,"data":{"status":"PROCESSING"}}`}
	dropped := soMarkPollReply{0, ""}
	unavailable := soMarkPollReply{503, `{}`}
	for _, tc := range []struct {
		name    string
		replies []soMarkPollReply
		polls   int
		wantErr string
	}{
		{"transient failures", []soMarkPollReply{dropped, unavailable, {429, `{}`}, {200, `<html>`}, done}, 5, ""},
		{"a task not visible yet", []soMarkPollReply{{200, `{"code":1133}`}, done}, 2, ""},
		{"progress resets the count", []soMarkPollReply{unavailable, unavailable, unavailable, unavailable, running, unavailable, unavailable, unavailable, unavailable, done}, 10, ""},
		{"a broken endpoint", []soMarkPollReply{unavailable}, maxSoMarkDriverPollFailures, "after 5 consecutive failures"},
		{"a rejected credential", []soMarkPollReply{{401, `{"code":1107,"data":{"reason":"invalid_token"}}`}}, 1, "reason=invalid_token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			driver, submits, polls := soMarkPollDriver(t, tc.replies...)
			apiKey, modelName := "somark-test-key", "SoMark-model"
			response, err := driver.OCRFile(t.Context(), &modelName, []byte("%PDF-1.4"), nil, &APIConfig{ApiKey: &apiKey}, nil, nil)
			if tc.wantErr == "" {
				if err != nil || response.Text == nil || *response.Text != "parsed" {
					t.Fatalf("response, err = %#v, %v", response, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want %q in it", err, tc.wantErr)
			}
			if *submits != 1 || *polls != tc.polls {
				t.Fatalf("submits/polls = %d/%d, want 1/%d", *submits, *polls, tc.polls)
			}
		})
	}
}

func soMarkUsageDriver(t *testing.T, handler http.HandlerFunc) *SoMarkModel {
	t.Helper()
	withSSRFBypass(t)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return NewSoMarkModel(
		map[string]string{"default": server.URL + "/api/v1"},
		URLSuffix{OCR: "parse/async", Tasks: "parse/async_check", Balance: "usage"},
	)
}

func TestSoMarkBalanceReadsUsedPages(t *testing.T) {
	for name, tc := range map[string]struct {
		usage string
		want  string
	}{
		"documented names": {
			usage: `{"consumed_total_pages":57,"projects":[{"project_id":"prj_60","project_name":"contracts","consumed_pages":50},{"project_id":null,"project_name":null,"consumed_pages":7}]}`,
			want:  `{"projects":[{"project_id":"prj_60","project_name":"contracts","total_pages":50},{"project_id":null,"project_name":null,"total_pages":7}],"total_pages":57}`,
		},
		"older server": {
			usage: `{"total_pages":9,"projects":[{"project_id":"prj_1","project_name":"a","total_pages":9}]}`,
			want:  `{"projects":[{"project_id":"prj_1","project_name":"a","total_pages":9}],"total_pages":9}`,
		},
		"a documented zero wins": {
			usage: `{"consumed_total_pages":0,"total_pages":99,"projects":[]}`,
			want:  `{"projects":[],"total_pages":0}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			driver := soMarkUsageDriver(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/usage" {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				if got := r.PostFormValue("api_key"); got != "sk-test" {
					t.Errorf("api_key = %q", got)
				}
				if got := r.Header.Get("Authorization"); got != "" {
					t.Errorf("Authorization = %q, want none with an API key", got)
				}
				_, _ = w.Write([]byte(`{"code":0,"data":{"remaining_paid_pages":1200,"remaining_free_pages_today":8,"remaining_free_pages_this_month":180,"daily_free_limit":300,"usage":` + tc.usage + `}}`))
			})
			apiKey := "sk-test"
			got, err := driver.Balance(t.Context(), &APIConfig{ApiKey: &apiKey})
			if err != nil {
				t.Fatalf("Balance: %v", err)
			}
			if got["balance"] != int64(1200) || got["currency"] != "pages" || got["remaining_free_pages_today"] != int64(8) || got["daily_free_limit"] != int64(300) {
				t.Errorf("Balance = %v", got)
			}
			if _, ok := got["monthly_free_limit"]; ok {
				t.Error("monthly_free_limit set although SoMark did not send it")
			}
			usage, _ := json.Marshal(got["usage"])
			if string(usage) != tc.want {
				t.Errorf("usage = %s, want %s", usage, tc.want)
			}
		})
	}
}

func TestSoMarkBalanceSendsSignInAsBearer(t *testing.T) {
	previous := common.SoMarkSessionToken
	t.Cleanup(func() { common.SoMarkSessionToken = previous })
	common.SoMarkSessionToken = func(context.Context, string, string) (string, error) { return "token-1", nil }

	driver := soMarkUsageDriver(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer token-1" {
			t.Errorf("Authorization = %q", got)
		}
		if r.PostFormValue("api_key") != "" {
			t.Error("api_key sent together with a sign-in")
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"remaining_paid_pages":1}}`))
	})
	credential := common.SoMarkSessionPrefix + "session-1"
	got, err := driver.Balance(t.Context(), &APIConfig{ApiKey: &credential})
	if err != nil {
		t.Fatalf("Balance: %v", err)
	}
	if _, ok := got["usage"]; ok {
		t.Error("usage set although SoMark sent none")
	}
}

func TestSoMarkBalanceErrors(t *testing.T) {
	driver := soMarkUsageDriver(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"code":1107,"message":"无效的API密钥","data":"无效"}`))
	})
	apiKey := "bad-key"
	if _, err := driver.Balance(t.Context(), &APIConfig{ApiKey: &apiKey}); err == nil || !strings.Contains(err.Error(), "invalid or missing API key") {
		t.Errorf("rejected key: %v", err)
	}
	empty := ""
	if _, err := driver.Balance(t.Context(), &APIConfig{ApiKey: &empty}); err == nil || !strings.Contains(err.Error(), "needs an API key or a sign-in") {
		t.Errorf("no credential: %v", err)
	}
}
