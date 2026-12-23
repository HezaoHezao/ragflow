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

import { fireEvent, render, screen } from '@testing-library/react';

import { startSoMarkSignIn } from '@/services/somark-service';
import {
  SoMarkAuthMethod,
  SoMarkOxrBaseUrl,
  SoMarkSignIn,
} from '../somark-sign-in';

jest.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));
jest.mock('@tanstack/react-query', () => ({
  useQueryClient: () => ({ invalidateQueries: jest.fn() }),
}));
jest.mock('@/hooks/use-llm-request', () => ({ LlmKeys: {} }));
jest.mock('@/services/somark-service', () => ({
  startSoMarkSignIn: jest.fn(() =>
    Promise.resolve({ data: { code: 1, message: 'refused' } }),
  ),
  pollSoMarkSignIn: jest.fn(),
}));
jest.mock('@/components/ui/message', () => ({
  __esModule: true,
  default: { error: jest.fn(), success: jest.fn() },
}));

const formRef = { current: null };

describe('SoMarkSignIn', () => {
  beforeEach(() => {
    jest.clearAllMocks();
    window.open = jest.fn(() => null);
  });

  it('offers sign-in and API key side by side', () => {
    const onMethodChange = jest.fn();
    render(
      <SoMarkSignIn
        providerName="SoMark"
        formRef={formRef}
        onMethodChange={onMethodChange}
      />,
    );

    expect(screen.queryByText('siteChina')).toBeNull();
    fireEvent.click(screen.getByText('useApiKey'));
    expect(onMethodChange).toHaveBeenCalledWith(SoMarkAuthMethod.ApiKey);
  });

  it.each([
    ['siteChina', 'cn'],
    ['siteGlobal', 'global'],
  ])('asks for the site before signing in: %s', (button, site) => {
    render(<SoMarkSignIn providerName="SoMark" formRef={formRef} />);

    fireEvent.click(screen.getByText('signIn'));
    expect(startSoMarkSignIn).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText(button));
    expect(startSoMarkSignIn).toHaveBeenCalledWith(
      expect.objectContaining({ site }),
    );
  });
});

describe('SoMarkSignIn with the OXR Free API', () => {
  const renderWith = (values: Record<string, string>) => {
    const ref = {
      current: {
        getValues: (name: string) => values[name],
        form: {
          setValue: (name: string, value: string) => {
            values[name] = value;
          },
        },
      },
    };
    const onMethodChange = jest.fn();
    render(
      <SoMarkSignIn
        providerName="SoMark"
        formRef={ref as any}
        method={SoMarkAuthMethod.Oxr}
        onMethodChange={onMethodChange}
      />,
    );
    return onMethodChange;
  };

  it('fills in its address without a key, and restores both on the way back', () => {
    const saved = { api_key: '********', base_url: 'https://somark.ai/api/v1' };
    const values: Record<string, string> = { ...saved };
    const onMethodChange = renderWith(values);

    fireEvent.click(screen.getByText('useOxr'));
    fireEvent.click(screen.getByText('useOxr'));
    expect(onMethodChange).toHaveBeenCalledWith(SoMarkAuthMethod.Oxr);
    expect(values).toEqual({ api_key: '', base_url: SoMarkOxrBaseUrl });
    expect(screen.getByText('oxrLimits')).toBeTruthy();

    fireEvent.click(screen.getByText('useApiKey'));
    expect(values).toEqual(saved);
  });

  it('asks for an address when an instance saved with it moves to an API key', () => {
    const values = { api_key: '', base_url: SoMarkOxrBaseUrl };
    renderWith(values);

    fireEvent.click(screen.getByText('useApiKey'));
    expect(values).toEqual({ api_key: '', base_url: '' });
  });
});

describe('SoMarkSignIn status', () => {
  it.each([
    [{ method: 'api_key' as const }, 'statusApiKey', 'signIn'],
    [{ method: 'oxr' as const }, 'statusOxr', 'signIn'],
    [
      {
        method: 'sign_in' as const,
        base_url: 'https://somark.cn/api/v1',
        expires_at: 4102444800,
      },
      'statusSignIn',
      'signInAgain',
    ],
  ])('names how the instance is authenticated: %s', (status, label, button) => {
    render(
      <SoMarkSignIn providerName="SoMark" formRef={formRef} status={status} />,
    );

    expect(screen.getByText(label)).toBeTruthy();
    expect(screen.getByRole('button', { name: button })).toBeTruthy();
  });
});
