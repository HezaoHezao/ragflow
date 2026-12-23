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

package service

import (
	"testing"

	"ragflow/internal/common"
	"ragflow/internal/entity"
)

func TestSoMarkInstanceAuthStatus(t *testing.T) {
	db := setupModelProviderServiceTestDB(t)
	useModelProviderServiceTestDB(t, db)
	seedModelProviderServiceScope(t, db)
	if err := db.Create(&entity.TenantModelProvider{ID: "provider-somark", UserID: "user-1", TenantID: "user-1", ProviderName: "SoMark"}).Error; err != nil {
		t.Fatal(err)
	}
	oxr := `{"base_url":"https://free-oxr.somark.cn/api/v1"}`
	for name, tc := range map[string]struct{ key, extra, want string }{
		"key":            {"sk-1", `{"base_url":"https://somark.cn/api/v1"}`, SoMarkAuthByAPIKey},
		"private":        {"", `{"base_url":"http://10.0.0.5/api/v1"}`, SoMarkAuthNone},
		"oxr":            {"", oxr, SoMarkAuthOXR},
		"oxr, old key":   {"sk-1", oxr, SoMarkAuthOXR},
		"oxr, old login": {common.SoMarkSessionPrefix + "s1", oxr, SoMarkAuthOXR},
	} {
		t.Run(name, func(t *testing.T) {
			instance := &entity.TenantModelInstance{ID: "instance-somark", ProviderID: "provider-somark", InstanceName: "docs", APIKey: tc.key, Status: "active", Extra: tc.extra}
			if err := db.Create(instance).Error; err != nil {
				t.Fatal(err)
			}
			defer db.Delete(instance)
			status, _, err := NewModelProviderService().SoMarkInstanceAuthStatus(serviceTestContext(t, "user-1", "user-1"), "SoMark", "docs")
			if err != nil || status.Method != tc.want {
				t.Fatalf("status, err = %+v, %v, want %s", status, err, tc.want)
			}
		})
	}
}
