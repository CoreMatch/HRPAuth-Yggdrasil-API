// This utility acts as a bridge between the SDK and the Armorial WebUI host application.
// When the SDK is aggregated, these relative imports will point to the host's actual utilities.

export { BackendUrl, getCachedRealBackendUrl, getRealBackendUrl } from '../../../../../utils/config';
export { request } from '../../../../../utils/api';
export type { ApiResponse } from '../../../../../utils/api';
export { getAccountSession, getAuthToken, getUid, getMbeEnabled, setMbeEnabled } from '../../../../../utils/cookie';
export { readAccountData, writeAccountData } from '../../../../../utils/accountCache';
export { dataCache } from '../../../../../utils/dataCache';

const SERVICE_PREFIX = '/yggdrasil-api';

export function getServiceBackendUrl(baseUrl: string): string {
  const base = (baseUrl || '').replace(/\/$/, '');
  return `${base}${SERVICE_PREFIX}`;
}

export function buildServiceUrl(baseUrl: string, path: string): string {
  if (!path) {
    return getServiceBackendUrl(baseUrl);
  }
  const cleanPath = path.startsWith('/') ? path : `/${path}`;
  return `${getServiceBackendUrl(baseUrl)}${cleanPath}`;
}
