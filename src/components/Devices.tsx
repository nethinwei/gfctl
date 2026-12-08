import React, { useEffect, useState } from 'react';

import { dateTimeFormat } from '@grafana/data';
import { Alert, ConfirmButton, InteractiveTable, LinkButton, Stack, Text } from '@grafana/ui';

import { Device, listDevices, revokeDevice } from '../api';

/** The devices the signed-in user approved, with a way to sign each out. */
export function Devices() {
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
      .catch((e: Error) => live && setError(e.message));
    return () => {
      live = false;
    };
  }, [version]);

  const revoke = async (id: string) => {
    try {
      await revokeDevice(id);
      setVersion((v) => v + 1);
    } catch (e: any) {
      setError(e.message);
    }
  };

  const columns = [
    { id: 'hostname', header: 'Device', cell: ({ row }: any) => row.original.hostname || 'unknown' },
    { id: 'client', header: 'Client' },
    { id: 'createdAt', header: 'Approved', cell: ({ row }: any) => dateTimeFormat(row.original.createdAt) },
    { id: 'lastUsedAt', header: 'Last refreshed', cell: ({ row }: any) => dateTimeFormat(row.original.lastUsedAt) },
    { id: 'expiresAt', header: 'Expires if unused', cell: ({ row }: any) => dateTimeFormat(row.original.expiresAt) },
    {
      id: 'actions',
      header: '',
      cell: ({ row }: any) => (
        <ConfirmButton confirmText="Sign out" confirmVariant="destructive" onConfirm={() => revoke(row.original.id)}>
          Sign out
        </ConfirmButton>
      ),
    },
  ];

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
        <InteractiveTable columns={columns} data={devices} getRowId={(d: Device) => d.id} />
      )}
      <div>
        <LinkButton variant="secondary" href="a/nethinwei-gfctl-app/device">
          Approve a login with a code
        </LinkButton>
      </div>
    </Stack>
  );
}
