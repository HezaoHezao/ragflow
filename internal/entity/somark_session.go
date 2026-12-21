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

package entity

// SoMarkSession holds the tokens of one browser sign-in to SoMark. A provider
// instance refers to it in place of an API key.
type SoMarkSession struct {
	ID         string `gorm:"column:id;primaryKey;size:32" json:"id"`
	UserID     string `gorm:"column:user_id;size:32;not null;index" json:"user_id"`
	ClientID   string `gorm:"column:client_id;size:64;not null" json:"client_id"`
	AuthOrigin string `gorm:"column:auth_origin;size:255;not null" json:"auth_origin"`
	// APIBase is the only origin the access token is sent to.
	APIBase      string `gorm:"column:api_base;size:255;not null" json:"api_base"`
	AccessToken  string `gorm:"column:access_token;type:text;not null" json:"-"`
	RefreshToken string `gorm:"column:refresh_token;type:text;not null" json:"-"`
	ProjectName  string `gorm:"column:project_name;size:255" json:"project_name"`
	// Unix seconds.
	AccessExpiresAt  int64 `gorm:"column:access_expires_at;not null" json:"access_expires_at"`
	SessionExpiresAt int64 `gorm:"column:session_expires_at;not null" json:"session_expires_at"`
	BaseModel
}

// TableName specify table name
func (SoMarkSession) TableName() string {
	return "somark_session"
}
