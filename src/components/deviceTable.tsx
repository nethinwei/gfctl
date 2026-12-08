import React, { useEffect, useState } from 'react';

import { dateTimeFormat } from '@grafana/data';
import { CellProps, Column, ConfirmButton, Stack } from '@grafana/ui';

import { Device, errorMessage } from '../api';

/** Loads a device list and reloads it after an action; shared by the user and admin views. */
export function useDeviceList(load: () => Promise<Device[]>) {
  const [devices, setDevices] = useState<Device[] | null>(null);
  const [error, setError] = useState('');
  const [version, setVersion] = useState(0); // bumped to reload the list

  useEffect(() => {
    let live = true;
    load()
      .then((d) => {
        if (live) {
          setDevices(d);
          setError('');
        }
      })
      .catch((e) => live && setError(errorMessage(e)));
    return () => {
      live = false;
    };
  }, [load, version]);

  // run performs an action, then reloads the list or shows the error.
  const run = async (action: () => Promise<unknown>) => {
    try {
      await action();
      setVersion((v) => v + 1);
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  return { devices, error, run };
}

const dateCell =
  (key: 'createdAt' | 'lastUsedAt' | 'expiresAt') =>
  ({ row }: CellProps<Device>) =>
    dateTimeFormat(row.original[key]);

interface ColumnOptions {
  onRevoke: (d: Device) => void;
  /** Admin view: show the user, and offer to sign out all their devices. */
  onRevokeUser?: (login: string) => void;
}

export function deviceColumns({ onRevoke, onRevokeUser }: ColumnOptions): Array<Column<Device>> {
  const user: Array<Column<Device>> = onRevokeUser ? [{ id: 'login', header: 'User' }] : [];
  return [
    ...user,
    { id: 'hostname', header: 'Device', cell: ({ row }: CellProps<Device>) => row.original.hostname || 'unknown' },
    { id: 'client', header: 'Client' },
    { id: 'createdAt', header: 'Approved', cell: dateCell('createdAt') },
    { id: 'lastUsedAt', header: 'Last refreshed', cell: dateCell('lastUsedAt') },
    { id: 'expiresAt', header: 'Expires if unused', cell: dateCell('expiresAt') },
    {
      id: 'actions',
      header: '',
      cell: ({ row }: CellProps<Device>) => (
        <Stack gap={1} justifyContent="flex-end">
          <ConfirmButton confirmText="Sign out" confirmVariant="destructive" onConfirm={() => onRevoke(row.original)}>
            Sign out
          </ConfirmButton>
          {onRevokeUser && (
            <ConfirmButton
              confirmText={`Sign out all devices of ${row.original.login}`}
              confirmVariant="destructive"
              onConfirm={() => onRevokeUser(row.original.login)}
            >
              All of this user
            </ConfirmButton>
          )}
        </Stack>
      ),
    },
  ];
}
