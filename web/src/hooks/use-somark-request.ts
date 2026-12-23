import { fetchSoMarkAuthStatus } from '@/services/somark-service';
import { useQuery } from '@tanstack/react-query';

/** How a saved SoMark instance is authenticated. */
export interface SoMarkAuthStatus {
  method: 'sign_in' | 'api_key' | 'oxr' | 'none';
  project_name?: string;
  base_url?: string;
  /** When the sign-in ends, in Unix seconds; absent once it is over. */
  expires_at?: number;
}

export const SoMarkKeys = {
  authStatus: (providerName: string, instanceName: string) =>
    ['somarkAuthStatus', providerName, instanceName] as const,
};

export const useSoMarkAuthStatus = (
  providerName: string,
  instanceName: string,
  enabled: boolean,
) =>
  useQuery({
    queryKey: SoMarkKeys.authStatus(providerName, instanceName),
    enabled,
    // Saving a key on the card changes the answer: ask again on each mount.
    gcTime: 0,
    queryFn: async (): Promise<SoMarkAuthStatus | undefined> => {
      const { data } = await fetchSoMarkAuthStatus({
        provider_name: providerName,
        instance_name: instanceName,
      });
      return data?.code === 0 ? data.data : undefined;
    },
  });
