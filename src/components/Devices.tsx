import React, { useEffect, useState } from 'react';

import { dateTimeFormat } from '@grafana/data';
import { Alert, CellProps, Column, ConfirmButton, InteractiveTable, LinkButton, Stack, Text } from '@grafana/ui';

import { Device, errorMessage, listDevices, revokeDevice } from '../api';

/** The devices the signed-in user approved, with a way to sign each out. */
export function Devices() {
  const { devices, error, revoke } = useDevices();
  return (
    <Stack direction="column" gap={2}>
      <Text color="secondary">
        Devices where you logged in with <code>gfctl login</code>. Each one acts with your Grafana permissions. Signing
        a device out takes effect within the access token lifetime.
      </Text>
      {error && (
        <Alert severity="error" title="Cannot load devices">
          {error}
        </Alert>
      )}
      {devices && devices.length === 0 && <Text italic>No devices.</Text>}
      {devices && devices.length > 0 && (
        <InteractiveTable columns={deviceColumns(revoke)} data={devices} getRowId={(d: Device) => d.id} />
      )}
      <div>
        <LinkButton variant="secondary" href="a/nethinwei-gfctl-app/device">
          Approve a login with a code
        </LinkButton>
      </div>
    </Stack>
  );
}

function useDevices() {
  const [devices, setDevices] = useState<Device[] | null>(null);
  const [error, setError] = useState('');
  const [version, setVersion] = useState(0); // bumped to reload the list

  useEffect(() => {
    let live = true;
    listDevices()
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
  }, [version]);

  const revoke = async (id: string) => {
    try {
      await revokeDevice(id);
      setVersion((v) => v + 1);
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  return { devices, error, revoke };
}

const dateCell =
  (key: 'createdAt' | 'lastUsedAt' | 'expiresAt') =>
  ({ row }: CellProps<Device>) =>
    dateTimeFormat(row.original[key]);

function deviceColumns(revoke: (id: string) => void): Array<Column<Device>> {
  return [
    { id: 'hostname', header: 'Device', cell: ({ row }: CellProps<Device>) => row.original.hostname || 'unknown' },
    { id: 'client', header: 'Client' },
    { id: 'createdAt', header: 'Approved', cell: dateCell('createdAt') },
    { id: 'lastUsedAt', header: 'Last refreshed', cell: dateCell('lastUsedAt') },
    { id: 'expiresAt', header: 'Expires if unused', cell: dateCell('expiresAt') },
    {
      id: 'actions',
      header: '',
      cell: ({ row }: CellProps<Device>) => (
        <ConfirmButton confirmText="Sign out" confirmVariant="destructive" onConfirm={() => revoke(row.original.id)}>
          Sign out
        </ConfirmButton>
      ),
    },
  ];
}
