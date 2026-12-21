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

package migration

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"ragflow/internal/entity"
)

func TestAddSoMarkSessionUpgradesExistingDatabase(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:somark-session?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get sql db: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	// Applying twice mirrors a retry after the table was created but before
	// the migration version was recorded.
	for attempt := 1; attempt <= 2; attempt++ {
		if err := addSoMarkSession(t.Context(), db); err != nil {
			t.Fatalf("attempt %d: addSoMarkSession() = %v", attempt, err)
		}
	}

	// The code reads and writes the table through the entity, so every column
	// and index of the entity must be there.
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(&entity.SoMarkSession{}); err != nil {
		t.Fatalf("parse entity: %v", err)
	}
	for _, column := range stmt.Schema.DBNames {
		if !db.Migrator().HasColumn("somark_session", column) {
			t.Errorf("somark_session.%s was not added", column)
		}
	}
	for _, index := range stmt.Schema.ParseIndexes() {
		if !db.Migrator().HasIndex("somark_session", index.Name) {
			t.Errorf("index %s was not added", index.Name)
		}
	}

	want := entity.SoMarkSession{ID: "s1", UserID: "u1", ClientID: "c", AuthOrigin: "o", APIBase: "a", AccessToken: "at", RefreshToken: "rt"}
	if err := db.Create(&want).Error; err != nil {
		t.Fatalf("save session: %v", err)
	}
	var got entity.SoMarkSession
	if err := db.Take(&got, "id = ?", "s1").Error; err != nil {
		t.Fatalf("read session: %v", err)
	}
	if got.AccessToken != "at" || got.RefreshToken != "rt" {
		t.Fatalf("session = %+v", got)
	}
}
