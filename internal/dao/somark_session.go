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
	"fmt"
	"sync"
	"time"

	"ragflow/internal/common"
	"ragflow/internal/entity"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// soMarkRenewBefore renews an access token this long before it expires, so a
// request never leaves with a token about to lapse.
const soMarkRenewBefore = time.Minute

// soMarkRenewLocks serializes renewals of one session in this process; the row
// lock does it across processes. A refresh token works once, and using it twice
// revokes the session.
var soMarkRenewLocks sync.Map

func init() {
	common.SoMarkSessionToken = func(ctx context.Context, sessionID, requestURL string) (string, error) {
		return NewSoMarkSessionDAO().AccessToken(ctx, DB, sessionID, requestURL)
	}
}

// SoMarkSessionDAO stores SoMark sign-in sessions.
type SoMarkSessionDAO struct{}

// NewSoMarkSessionDAO creates the DAO.
func NewSoMarkSessionDAO() *SoMarkSessionDAO {
	return &SoMarkSessionDAO{}
}

// Save inserts the session, or replaces the one with the same id.
func (d *SoMarkSessionDAO) Save(ctx context.Context, db *gorm.DB, session *entity.SoMarkSession) error {
	return db.WithContext(ctx).Save(session).Error
}

// GetByID returns a session. Callers authorize access themselves.
func (d *SoMarkSessionDAO) GetByID(ctx context.Context, db *gorm.DB, id string) (*entity.SoMarkSession, error) {
	var session entity.SoMarkSession
	if err := db.WithContext(ctx).Take(&session, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, common.ErrSoMarkSignInAgain
		}
		return nil, fmt.Errorf("SoMark session: %w", err)
	}
	return &session, nil
}

// AccessToken returns a usable access token for a request to requestURL,
// renewing it first when it is about to expire.
func (d *SoMarkSessionDAO) AccessToken(ctx context.Context, db *gorm.DB, id, requestURL string) (string, error) {
	session, err := d.GetByID(ctx, db, id)
	if err != nil {
		return "", err
	}
	if !common.SoMarkSameOrigin(requestURL, session.APIBase) {
		return "", fmt.Errorf("%w: it belongs to %s, so set that as the Base URL", common.ErrSoMarkSignInAgain, session.APIBase)
	}
	if soMarkTokenFresh(session) {
		return session.AccessToken, nil
	}

	lock, _ := soMarkRenewLocks.LoadOrStore(id, &sync.Mutex{})
	mutex := lock.(*sync.Mutex)
	mutex.Lock()
	defer mutex.Unlock()

	var token string
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current entity.SoMarkSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&current, "id = ?", id).Error; err != nil {
			return err
		}
		// Another caller may have renewed while this one waited.
		if soMarkTokenFresh(&current) {
			token = current.AccessToken
			return nil
		}
		renewed, err := common.SoMarkRefresh(ctx, common.GetSSRFHTTPClient(), current.AuthOrigin, current.ClientID, current.RefreshToken)
		if err != nil {
			return err
		}
		current.AccessToken, current.RefreshToken = renewed.AccessToken, renewed.RefreshToken
		current.AccessExpiresAt = renewed.AccessExpiresAt.Unix()
		token = current.AccessToken
		return tx.Save(&current).Error
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func soMarkTokenFresh(session *entity.SoMarkSession) bool {
	return time.Now().Add(soMarkRenewBefore).Unix() < session.AccessExpiresAt
}
