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

package dao

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ragflow/internal/common"
	"ragflow/internal/entity"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestSoMarkSessionAccessToken(t *testing.T) {
	// The fake SoMark site listens on loopback.
	t.Setenv(common.EnvAllowAnyHost, "1")
	var renewals atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		renewals.Add(1)
		_, _ = w.Write([]byte(`{"code":0,"data":{"access_token":"at2","refresh_token":"rt2","expires_in":900}}`))
	}))
	t.Cleanup(server.Close)

	db, err := gorm.Open(sqlite.Open("file:somark_session?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&entity.SoMarkSession{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	sessions := NewSoMarkSessionDAO()
	ctx := context.Background()
	requestURL := server.URL + "/api/v1/parse/async"
	save := func(expires time.Time) {
		t.Helper()
		if err := sessions.Save(ctx, db, &entity.SoMarkSession{
			ID: "s1", UserID: "u1", ClientID: "c", AuthOrigin: server.URL, APIBase: server.URL + "/api/v1",
			AccessToken: "at1", RefreshToken: "rt1", AccessExpiresAt: expires.Unix(),
		}); err != nil {
			t.Fatalf("save: %v", err)
		}
	}

	save(time.Now().Add(10 * time.Minute))
	token, err := sessions.AccessToken(ctx, db, "s1", requestURL)
	if err != nil || token != "at1" || renewals.Load() != 0 {
		t.Fatalf("fresh: token = %q, renewals = %d, err = %v", token, renewals.Load(), err)
	}

	// A refresh token works once: concurrent callers must share one renewal.
	save(time.Now())
	var group sync.WaitGroup
	for range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			token, err := sessions.AccessToken(ctx, db, "s1", requestURL)
			if err != nil || token != "at2" {
				t.Errorf("renewed: token = %q, err = %v", token, err)
			}
		}()
	}
	group.Wait()
	if renewals.Load() != 1 {
		t.Fatalf("renewals = %d, want 1", renewals.Load())
	}
	stored, err := sessions.GetByID(ctx, db, "s1")
	if err != nil || stored.RefreshToken != "rt2" {
		t.Fatalf("stored = %+v, err = %v", stored, err)
	}

	if _, err := sessions.AccessToken(ctx, db, "s1", "https://evil.example/api/v1/parse/async"); !errors.Is(err, common.ErrSoMarkSignInAgain) {
		t.Fatalf("another site: err = %v", err)
	}
	if _, err := sessions.AccessToken(ctx, db, "missing", requestURL); !errors.Is(err, common.ErrSoMarkSignInAgain) {
		t.Fatalf("missing session: err = %v", err)
	}
}
