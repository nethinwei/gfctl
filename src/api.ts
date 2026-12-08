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
  login: string;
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
  } catch (e) {
    const err = e as { data?: { error_description?: string; message?: string }; statusText?: string };
    throw new Error(err.data?.error_description ?? err.data?.message ?? err.statusText ?? 'request failed');
  }
}

export function errorMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

export const lookupDevice = (code: string) => call<DeviceRequest>('GET', '/device?code=' + encodeURIComponent(code));
export const decideDevice = (userCode: string, approve: boolean) =>
  call<{ approved: boolean }>('POST', approve ? '/device/approve' : '/device/deny', { userCode });
export const listDevices = () => call<Device[]>('GET', '/grants');
export const revokeDevice = (id: string) => call<{}>('DELETE', '/grants/' + encodeURIComponent(id));

// Server admins only; the plugin checks with Grafana.
export const listAllDevices = () => call<Device[]>('GET', '/admin/grants');
export const adminRevokeDevice = (id: string) => call<{}>('DELETE', '/admin/grants/' + encodeURIComponent(id));
export const adminRevokeUser = (login: string) =>
  call<{ signedOut: number }>('DELETE', '/admin/users/' + encodeURIComponent(login) + '/grants');
