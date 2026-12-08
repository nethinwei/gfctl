import React, { useEffect, useState } from 'react';

import { Alert, Text } from '@grafana/ui';

import { decideDevice, errorMessage, lookupDevice } from '../api';
import { ApprovalState, CodeForm, LoginRequest } from './ApprovalParts';

/** The approval page: look up a login by its code, then approve or deny it. */
export function DeviceApproval({ initialCode }: { initialCode: string }) {
  const { state, busy, load, decide } = useApproval(initialCode);
  switch (state.kind) {
    case 'loading':
      return <Text color="secondary">Loading…</Text>;
    case 'review':
      return <LoginRequest request={state.request} busy={busy} onDecide={decide} />;
    case 'done':
      return <Outcome approved={state.approved} />;
    default:
      return <CodeForm initialCode={initialCode} error={state.kind === 'error' ? state.message : ''} onSubmit={load} />;
  }
}

function useApproval(initialCode: string) {
  const [state, setState] = useState<ApprovalState>(initialCode ? { kind: 'loading' } : { kind: 'enter' });
  const [busy, setBusy] = useState(false);

  // The lookup of the code in the link; its result arrives asynchronously.
  useEffect(() => {
    if (!initialCode) {
      return;
    }
    let live = true;
    lookupDevice(initialCode)
      .then((request) => live && setState({ kind: 'review', request }))
      .catch((e) => live && setState({ kind: 'error', message: errorMessage(e) }));
    return () => {
      live = false;
    };
  }, [initialCode]);

  const load = async (code: string) => {
    setState({ kind: 'loading' });
    try {
      setState({ kind: 'review', request: await lookupDevice(code) });
    } catch (e) {
      setState({ kind: 'error', message: errorMessage(e) });
    }
  };

  const decide = async (approve: boolean) => {
    if (state.kind !== 'review') {
      return;
    }
    setBusy(true);
    try {
      await decideDevice(state.request.userCode, approve);
      setState({ kind: 'done', approved: approve });
    } catch (e) {
      setState({ kind: 'error', message: errorMessage(e) });
    } finally {
      setBusy(false);
    }
  };

  return { state, busy, load, decide };
}

function Outcome({ approved }: { approved: boolean }) {
  return approved ? (
    <Alert severity="success" title="Device approved">
      You can close this page and return to your terminal. To sign the device out later, open{' '}
      <a href="a/nethinwei-gfctl-app/devices">your devices</a>.
    </Alert>
  ) : (
    <Alert severity="info" title="Login denied">
      The device did not get access.
    </Alert>
  );
}
