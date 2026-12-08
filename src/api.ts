import { getBackendSrv } from '@grafana/runtime';
import { lastValueFrom } from 'rxjs';

const base = '/api/plugins/nethinwei-gfctl-app/resources';

export interface DeviceRequest {
  userCode: string;
  hostname: string;
  client: string;
  createdAt: string;
  expiresAt: string;
  status: string;
}

export interface Device {
  id: string;
  hostname: string;
  client: string;
  createdAt: string;
  lastUsedAt: string;
  expiresAt: string;
}

/** Calls the plugin backend; failures become an Error with the backend's description. */
async function call<T>(method: string, path: string, data?: unknown): Promise<T> {
  try {
    const res = await lastValueFrom(
      getBackendSrv().fetch<T>({ method, url: base + path, data, showErrorAlert: false, showSuccessAlert: false })
    );
    return res.data;
  } catch (e: any) {
    throw new Error(e?.data?.error_description ?? e?.data?.message ?? e?.statusText ?? 'request failed');
  }
}

export const lookupDevice = (code: string) => call<DeviceRequest>('GET', '/device?code=' + encodeURIComponent(code));
export const decideDevice = (userCode: string, approve: boolean) =>
  call<{ approved: boolean }>('POST', approve ? '/device/approve' : '/device/deny', { userCode });
export const listDevices = () => call<Device[]>('GET', '/grants');
export const revokeDevice = (id: string) => call<{}>('DELETE', '/grants/' + encodeURIComponent(id));
