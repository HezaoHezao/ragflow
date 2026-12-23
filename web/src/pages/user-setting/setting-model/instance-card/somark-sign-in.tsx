/*
 *  Copyright 2026 The InfiniFlow Authors. All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *      http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 */

import { DynamicFormRef } from '@/components/dynamic-form';
import { Button } from '@/components/ui/button';
import message from '@/components/ui/message';
import { LlmKeys } from '@/hooks/use-llm-request';
import { SoMarkAuthStatus, SoMarkKeys } from '@/hooks/use-somark-request';
import { cn } from '@/lib/utils';
import { pollSoMarkSignIn, startSoMarkSignIn } from '@/services/somark-service';
import { useQueryClient } from '@tanstack/react-query';
import dayjs from 'dayjs';
import { KeyRound, LogIn } from 'lucide-react';
import { FC, RefObject, useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';

export enum SoMarkAuthMethod {
  SignIn = 'sign-in',
  ApiKey = 'api-key',
}

enum SoMarkSite {
  China = 'cn',
  Global = 'global',
}

/** The fields that only the API Key method shows. */
export const SoMarkApiKeyFields = ['api_key', 'base_url'];

const SessionPrefix = 'somark-session:';

interface SoMarkSignInProps {
  providerName: string;
  /** Set for a saved instance: the server stores the sign-in on it. */
  instanceName?: string;
  formRef: RefObject<DynamicFormRef | null>;
  /** The chosen method, for a card that also takes an API key. */
  method?: SoMarkAuthMethod;
  /** Leave out to offer sign-in only. */
  onMethodChange?: (method: SoMarkAuthMethod) => void;
  /** How the saved instance is authenticated now. */
  status?: SoMarkAuthStatus;
}

interface Waiting {
  code: string;
  url: string;
}

/**
 * How the SoMark provider card gets its credential: browser sign-in or an API
 * Key. Sign-in asks for the site, opens SoMark's approval page in a popup and
 * polls until the user has decided. A new instance gets the returned
 * credential in its form; a saved one is updated by the server.
 */
export const SoMarkSignIn: FC<SoMarkSignInProps> = ({
  providerName,
  instanceName,
  formRef,
  method,
  onMethodChange,
  status,
}) => {
  const { t } = useTranslation('translation', { keyPrefix: 'setting.somark' });
  const queryClient = useQueryClient();
  const [waiting, setWaiting] = useState<Waiting | null>(null);
  const [project, setProject] = useState<string | null>(null);
  const [choosingSite, setChoosingSite] = useState(false);
  // Bumped to abandon the running poll loop.
  const attempt = useRef(0);

  useEffect(
    () => () => {
      attempt.current += 1;
    },
    [],
  );

  const setField = useCallback(
    (name: string, value: string) => {
      const form = (formRef.current as any)?.form;
      form?.setValue(name, value, { shouldDirty: true, shouldValidate: true });
    },
    [formRef],
  );

  const finish = useCallback(
    (result: any) => {
      if (result.status !== 'approved') {
        message.error(
          t(result.status === 'denied' ? 'signInDenied' : 'signInExpired'),
        );
        return;
      }
      setProject(result.project_name || '');
      setField('base_url', result.base_url);
      if (instanceName) {
        queryClient.invalidateQueries({
          queryKey: LlmKeys.providerInstances(providerName),
        });
        queryClient.invalidateQueries({
          queryKey: SoMarkKeys.authStatus(providerName, instanceName),
        });
      } else {
        setField('api_key', result.credential);
      }
      message.success(t('signInApproved'));
    },
    [instanceName, providerName, queryClient, setField, t],
  );

  const signIn = useCallback(
    async (site: SoMarkSite) => {
      // Opened before the request: a window opened later counts as a popup the
      // user did not ask for.
      const popup = window.open(
        '',
        'ragflow-somark-sign-in',
        'width=640,height=760',
      );
      if (popup) popup.opener = null;
      const current = ++attempt.current;
      setProject(null);

      try {
        const { data } = await startSoMarkSignIn({
          site,
          page_origin: window.location.origin,
          provider_name: instanceName ? providerName : undefined,
          instance_name: instanceName,
        });
        if (data.code !== 0) {
          popup?.close();
          message.error(data.message || t('signInFailed'));
          return;
        }
        const flow = data.data;
        if (popup) popup.location.href = flow.authorization_url;
        setWaiting({
          code: flow.verification_code,
          url: flow.authorization_url,
        });

        const deadline = Date.now() + flow.expires_in * 1000;
        while (attempt.current === current) {
          await new Promise((resolve) =>
            setTimeout(resolve, flow.interval * 1000),
          );
          if (attempt.current !== current) return;
          const { data: polled } = await pollSoMarkSignIn({
            flow_id: flow.flow_id,
          });
          if (polled.code !== 0) {
            message.error(polled.message || t('signInFailed'));
            break;
          }
          if (polled.data.status !== 'pending') {
            popup?.close();
            finish(polled.data);
            break;
          }
          if (Date.now() > deadline) {
            message.error(t('signInExpired'));
            break;
          }
        }
      } catch {
        popup?.close();
        message.error(t('signInFailed'));
      }
      if (attempt.current === current) setWaiting(null);
    },
    [finish, instanceName, providerName, t],
  );

  const chooseSignIn = useCallback(() => {
    setChoosingSite(true);
    onMethodChange?.(SoMarkAuthMethod.SignIn);
  }, [onMethodChange]);

  const chooseApiKey = useCallback(() => {
    // Abandons a sign-in that is still waiting.
    attempt.current += 1;
    setWaiting(null);
    setProject(null);
    setChoosingSite(false);
    // A sign-in credential is not a key the user can edit.
    const key = formRef.current?.getValues('api_key');
    if (typeof key === 'string' && key.startsWith(SessionPrefix)) {
      setField('api_key', '');
    }
    onMethodChange?.(SoMarkAuthMethod.ApiKey);
  }, [formRef, onMethodChange, setField]);

  const signInChina = useCallback(() => signIn(SoMarkSite.China), [signIn]);
  const signInGlobal = useCallback(() => signIn(SoMarkSite.Global), [signIn]);

  const signingIn =
    choosingSite && (!onMethodChange || method === SoMarkAuthMethod.SignIn);
  const signedIn = status?.method === 'sign_in';
  const expired = signedIn && !status?.expires_at;

  return (
    <div className="flex flex-col gap-3">
      {status && (
        <div
          className="flex flex-col gap-1 rounded-lg border border-border-button bg-bg-input px-3 py-2"
          data-testid="somark-auth-status"
        >
          <div className="flex items-center gap-2 text-sm text-text-primary">
            <span
              className={cn(
                'size-2 shrink-0 rounded-full',
                expired || status.method === 'none'
                  ? 'bg-state-error'
                  : 'bg-state-success',
              )}
            />
            {t(
              signedIn
                ? 'statusSignIn'
                : status.method === 'api_key'
                  ? 'statusApiKey'
                  : 'statusNone',
            )}
          </div>
          {signedIn && (
            <p className="text-xs text-text-secondary break-words">
              {expired
                ? t('statusExpired')
                : t('statusDetail', {
                    project: status.project_name,
                    site: new URL(status.base_url ?? '').host,
                    date: dayjs.unix(status.expires_at!).format('YYYY-MM-DD'),
                  })}
            </p>
          )}
          {signedIn && method === SoMarkAuthMethod.ApiKey && (
            <p className="text-xs text-text-secondary">{t('replaceSignIn')}</p>
          )}
        </div>
      )}

      <div className="flex gap-2">
        <Button
          type="button"
          variant={signingIn ? 'default' : 'outline'}
          className="flex-1"
          aria-pressed={signingIn}
          onClick={chooseSignIn}
        >
          <LogIn size={14} />
          {t(signedIn ? 'signInAgain' : 'signIn')}
        </Button>
        {onMethodChange && (
          <Button
            type="button"
            variant={method === SoMarkAuthMethod.ApiKey ? 'default' : 'outline'}
            className="flex-1"
            aria-pressed={method === SoMarkAuthMethod.ApiKey}
            onClick={chooseApiKey}
          >
            <KeyRound size={14} />
            {t('useApiKey')}
          </Button>
        )}
      </div>

      {signingIn && (
        <div className="flex flex-col gap-2">
          <span className="text-sm text-text-secondary">{t('signInSite')}</span>
          <div className="flex gap-2">
            <Button
              type="button"
              variant="secondary"
              className="flex-1"
              onClick={signInChina}
            >
              {t('siteChina')}
            </Button>
            <Button
              type="button"
              variant="secondary"
              className="flex-1"
              onClick={signInGlobal}
            >
              {t('siteGlobal')}
            </Button>
          </div>
        </div>
      )}

      {project !== null && (
        <p className="text-sm text-text-secondary break-words">
          {t('signInProject', { project })}
        </p>
      )}
      {waiting && (
        <p className="text-sm text-text-secondary">
          {t('signInWaiting', { code: waiting.code })}{' '}
          <a
            href={waiting.url}
            target="_blank"
            rel="noopener noreferrer"
            className="underline"
          >
            {t('signInOpenPage')}
          </a>
        </p>
      )}
    </div>
  );
};

export default SoMarkSignIn;
