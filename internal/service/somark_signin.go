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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"ragflow/internal/common"
	"ragflow/internal/dao"
	"ragflow/internal/engine/kvrocks"
	"ragflow/internal/entity"
	"ragflow/internal/permission"
)

// SoMark sign-in states, as the settings page sees them.
const (
	SoMarkSignInPending  = "pending"
	SoMarkSignInApproved = "approved"
	SoMarkSignInDenied   = "denied"
	SoMarkSignInExpired  = "expired"
)

// StartSoMarkSignInRequest starts a sign-in. With ProviderName and
// InstanceName the sign-in is stored on that saved instance once approved;
// without them the caller gets a credential to save with a new instance.
type StartSoMarkSignInRequest struct {
	Site         string `json:"site"`
	PageOrigin   string `json:"page_origin"`
	ProviderName string `json:"provider_name"`
	InstanceName string `json:"instance_name"`
}

// StartSoMarkSignInResponse says which page to open.
type StartSoMarkSignInResponse struct {
	FlowID           string `json:"flow_id"`
	AuthorizationURL string `json:"authorization_url"`
	VerificationCode string `json:"verification_code"`
	ExpiresIn        int    `json:"expires_in"`
	Interval         int    `json:"interval"`
}

// SoMarkSignInResult is the state of a sign-in. Credential stands in for the
// API key of a new instance; it names a session and holds no token.
type SoMarkSignInResult struct {
	Status      string `json:"status"`
	Credential  string `json:"credential,omitempty"`
	BaseURL     string `json:"base_url,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
}

type soMarkFlow struct {
	UserID       string              `json:"user_id"`
	Site         common.SoMarkSite   `json:"site"`
	DeviceCode   string              `json:"device_code"`
	ProviderName string              `json:"provider_name"`
	InstanceName string              `json:"instance_name"`
	ExpiresAt    int64               `json:"expires_at"`
	Result       *SoMarkSignInResult `json:"result,omitempty"`
}

// soMarkFlowLocks keeps two polls of one flow from redeeming its device code
// twice: the second redemption would be refused.
var soMarkFlowLocks sync.Map

func soMarkFlowKey(flowID string) string { return "somark_signin_flow:" + flowID }

// StartSoMarkSignIn asks SoMark for an approval page for the current user.
func (m *ModelProviderService) StartSoMarkSignIn(ctx context.Context, req *StartSoMarkSignInRequest) (*StartSoMarkSignInResponse, common.ErrorCode, error) {
	userID := strings.TrimSpace(permission.UserIDFromContext(ctx))
	if userID == "" {
		return nil, common.CodeUnauthorized, permission.ErrUnauthenticated
	}
	if req.InstanceName != "" {
		if _, _, code, err := m.soMarkInstance(ctx, req.ProviderName, req.InstanceName); err != nil {
			return nil, code, err
		}
	}
	site, err := common.SoMarkSiteFor(req.Site)
	if err != nil {
		return nil, common.CodeArgumentError, err
	}
	store := kvrocks.Get()
	if store == nil {
		return nil, common.CodeServerError, fmt.Errorf("not connected Redis client on the server")
	}

	flowID := common.GenerateUUID()
	approval, err := common.SoMarkStartSignIn(ctx, common.GetSSRFHTTPClient(), site, common.SoMarkCallbackURL(req.PageOrigin), flowID)
	if err != nil {
		return nil, common.CodeServerError, err
	}
	flow := soMarkFlow{
		UserID:       userID,
		Site:         site,
		DeviceCode:   approval.DeviceCode,
		ProviderName: req.ProviderName,
		InstanceName: req.InstanceName,
		ExpiresAt:    time.Now().Add(approval.ExpiresIn).Unix(),
	}
	if !store.SetObj(ctx, soMarkFlowKey(flowID), flow, approval.ExpiresIn) {
		return nil, common.CodeServerError, fmt.Errorf("failed to start the SoMark sign-in")
	}
	return &StartSoMarkSignInResponse{
		FlowID:           flowID,
		AuthorizationURL: approval.PageURL,
		VerificationCode: approval.VerificationCode,
		ExpiresIn:        int(approval.ExpiresIn / time.Second),
		Interval:         int(approval.Interval / time.Second),
	}, common.CodeSuccess, nil
}

// PollSoMarkSignIn reports whether the user has decided, and on approval stores
// the session.
func (m *ModelProviderService) PollSoMarkSignIn(ctx context.Context, flowID string) (*SoMarkSignInResult, common.ErrorCode, error) {
	userID := strings.TrimSpace(permission.UserIDFromContext(ctx))
	if userID == "" {
		return nil, common.CodeUnauthorized, permission.ErrUnauthenticated
	}
	store := kvrocks.Get()
	if store == nil {
		return nil, common.CodeServerError, fmt.Errorf("not connected Redis client on the server")
	}

	lock, _ := soMarkFlowLocks.LoadOrStore(flowID, &sync.Mutex{})
	mutex := lock.(*sync.Mutex)
	mutex.Lock()
	defer mutex.Unlock()

	raw, err := store.Get(ctx, soMarkFlowKey(flowID))
	var flow soMarkFlow
	if err != nil || raw == "" || json.Unmarshal([]byte(raw), &flow) != nil || flow.UserID != userID {
		soMarkFlowLocks.Delete(flowID)
		return &SoMarkSignInResult{Status: SoMarkSignInExpired}, common.CodeSuccess, nil
	}
	if flow.Result != nil {
		return flow.Result, common.CodeSuccess, nil
	}

	tokens, err := common.SoMarkRedeem(ctx, common.GetSSRFHTTPClient(), flow.Site, flow.DeviceCode)
	var result *SoMarkSignInResult
	switch {
	case errors.Is(err, common.ErrSoMarkPending):
		return &SoMarkSignInResult{Status: SoMarkSignInPending}, common.CodeSuccess, nil
	case errors.Is(err, common.ErrSoMarkDenied):
		result = &SoMarkSignInResult{Status: SoMarkSignInDenied}
	case errors.Is(err, common.ErrSoMarkExpired):
		result = &SoMarkSignInResult{Status: SoMarkSignInExpired}
	case err != nil:
		return nil, common.CodeServerError, err
	default:
		var code common.ErrorCode
		if result, code, err = m.saveSoMarkSession(ctx, &flow, tokens); err != nil {
			return nil, code, err
		}
	}

	// Kept until it expires, so a lost answer to this poll is not a lost sign-in.
	flow.Result = result
	if remaining := time.Until(time.Unix(flow.ExpiresAt, 0)); remaining > 0 {
		store.SetObj(ctx, soMarkFlowKey(flowID), flow, remaining)
	}
	return result, common.CodeSuccess, nil
}

// saveSoMarkSession stores an approved sign-in, and puts it on the saved
// instance the flow was started for.
func (m *ModelProviderService) saveSoMarkSession(ctx context.Context, flow *soMarkFlow, tokens *common.SoMarkTokens) (*SoMarkSignInResult, common.ErrorCode, error) {
	var instance *entity.TenantModelInstance
	sessionID := common.GenerateUUID()
	if flow.InstanceName != "" {
		var code common.ErrorCode
		var err error
		if _, instance, code, err = m.soMarkInstance(ctx, flow.ProviderName, flow.InstanceName); err != nil {
			return nil, code, err
		}
		// Signing in again keeps the instance's session id.
		if existing, ok := strings.CutPrefix(instance.APIKey, common.SoMarkSessionPrefix); ok {
			sessionID = existing
		}
	}

	session := &entity.SoMarkSession{
		ID:               sessionID,
		UserID:           flow.UserID,
		ClientID:         common.SoMarkClientID(),
		AuthOrigin:       flow.Site.AuthOrigin,
		APIBase:          tokens.APIBase,
		AccessToken:      tokens.AccessToken,
		RefreshToken:     tokens.RefreshToken,
		ProjectName:      tokens.ProjectName,
		AccessExpiresAt:  tokens.AccessExpiresAt.Unix(),
		SessionExpiresAt: tokens.SessionExpiresAt.Unix(),
	}
	if err := dao.NewSoMarkSessionDAO().Save(ctx, dao.DB, session); err != nil {
		return nil, common.CodeServerError, err
	}
	credential := common.SoMarkSessionPrefix + sessionID

	if instance != nil {
		extra := map[string]any{}
		if instance.Extra != "" {
			if err := json.Unmarshal([]byte(instance.Extra), &extra); err != nil {
				return nil, common.CodeServerError, err
			}
		}
		extra["base_url"] = tokens.APIBase
		encoded, err := json.Marshal(extra)
		if err != nil {
			return nil, common.CodeServerError, err
		}
		if err := m.modelInstanceDAO.UpdateByID(ctx, dao.DB, instance.ID,
			map[string]interface{}{"api_key": credential, "extra": string(encoded)}); err != nil {
			return nil, common.CodeServerError, err
		}
	}
	return &SoMarkSignInResult{
		Status:      SoMarkSignInApproved,
		Credential:  credential,
		BaseURL:     tokens.APIBase,
		ProjectName: tokens.ProjectName,
	}, common.CodeSuccess, nil
}

// How a saved SoMark instance is authenticated.
const (
	SoMarkAuthBySignIn = "sign_in"
	SoMarkAuthByAPIKey = "api_key"
	SoMarkAuthNone     = "none"
	// SoMarkAuthOXR is the OXR Free API, which takes no credential.
	SoMarkAuthOXR = "oxr"
)

// SoMarkAuthStatus tells the settings page how a saved instance is
// authenticated; the stored credential itself is only ever shown masked.
type SoMarkAuthStatus struct {
	Method      string `json:"method"`
	ProjectName string `json:"project_name,omitempty"`
	BaseURL     string `json:"base_url,omitempty"`
	// ExpiresAt is when the sign-in ends, in Unix seconds; 0 once it is over.
	ExpiresAt int64 `json:"expires_at,omitempty"`
}

// SoMarkInstanceAuthStatus reports how a saved instance is authenticated.
func (m *ModelProviderService) SoMarkInstanceAuthStatus(ctx context.Context, providerName, instanceName string) (*SoMarkAuthStatus, common.ErrorCode, error) {
	_, instance, code, err := m.soMarkInstance(ctx, providerName, instanceName)
	if err != nil {
		return nil, code, err
	}
	// The address decides first: a credential saved with this one is never sent.
	var extra struct {
		BaseURL string `json:"base_url"`
	}
	if json.Unmarshal([]byte(instance.Extra), &extra) == nil && common.SoMarkIsOXR(extra.BaseURL) {
		return &SoMarkAuthStatus{Method: SoMarkAuthOXR, BaseURL: common.SoMarkOXRBaseURL}, common.CodeSuccess, nil
	}
	sessionID, isSession := strings.CutPrefix(instance.APIKey, common.SoMarkSessionPrefix)
	if !isSession {
		method := SoMarkAuthByAPIKey
		if instance.APIKey == "" {
			method = SoMarkAuthNone
		}
		return &SoMarkAuthStatus{Method: method}, common.CodeSuccess, nil
	}
	status := &SoMarkAuthStatus{Method: SoMarkAuthBySignIn}
	session, err := dao.NewSoMarkSessionDAO().GetByID(ctx, dao.DB, sessionID)
	switch {
	case errors.Is(err, common.ErrSoMarkSignInAgain):
		return status, common.CodeSuccess, nil
	case err != nil:
		return nil, common.CodeServerError, err
	}
	status.ProjectName, status.BaseURL = session.ProjectName, session.APIBase
	if session.SessionExpiresAt > time.Now().Unix() {
		status.ExpiresAt = session.SessionExpiresAt
	}
	return status, common.CodeSuccess, nil
}

// soMarkInstance returns a saved SoMark instance the current user may change.
func (m *ModelProviderService) soMarkInstance(ctx context.Context, providerName, instanceName string) (*entity.TenantModelProvider, *entity.TenantModelInstance, common.ErrorCode, error) {
	provider, instance, code, err := m.resolveAuthorizedInstance(ctx, providerName, instanceName, permission.OperationUpdate)
	if err != nil {
		return nil, nil, code, err
	}
	if !strings.EqualFold(provider.ProviderName, "SoMark") {
		return nil, nil, common.CodeArgumentError, fmt.Errorf("instance %q is not a SoMark instance", instanceName)
	}
	return provider, instance, common.CodeSuccess, nil
}
