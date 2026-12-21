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
	"context"

	"gorm.io/gorm"
)

func init() {
	register("Add the SoMark sign-in session table", addSoMarkSession)
}

// soMarkSessionTable is this step's own definition of the table, so the schema
// a database migrates to does not depend on later changes to the entity.
type soMarkSessionTable struct {
	ID               string `gorm:"column:id;primaryKey;size:32"`
	UserID           string `gorm:"column:user_id;size:32;not null;index"`
	ClientID         string `gorm:"column:client_id;size:64;not null"`
	AuthOrigin       string `gorm:"column:auth_origin;size:255;not null"`
	APIBase          string `gorm:"column:api_base;size:255;not null"`
	AccessToken      string `gorm:"column:access_token;type:text;not null"`
	RefreshToken     string `gorm:"column:refresh_token;type:text;not null"`
	ProjectName      string `gorm:"column:project_name;size:255"`
	AccessExpiresAt  int64  `gorm:"column:access_expires_at;not null"`
	SessionExpiresAt int64  `gorm:"column:session_expires_at;not null"`
	MigrationSchemaBaseModel
}

func (soMarkSessionTable) TableName() string {
	return "somark_session"
}

// addSoMarkSession creates the table on databases whose baseline ran before
// SoMark sign-in existed. A new database already has it from the baseline.
func addSoMarkSession(ctx context.Context, db *gorm.DB) error {
	m := db.WithContext(ctx).Migrator()
	if m.HasTable(&soMarkSessionTable{}) {
		return nil
	}
	return m.CreateTable(&soMarkSessionTable{})
}
