import { css } from '@emotion/css';
import React, { useCallback, useEffect, useState } from 'react';

import { dateTimeFormat, GrafanaTheme2 } from '@grafana/data';
import { config } from '@grafana/runtime';
import { Alert, Button, Field, Input, LinkButton, Stack, Text, useStyles2 } from '@grafana/ui';

import { decideDevice, DeviceRequest, lookupDevice } from '../api';

type State =
  | { kind: 'enter' }
  | { kind: 'loading' }
  | { kind: 'review'; request: DeviceRequest }
  | { kind: 'done'; approved: boolean }
  | { kind: 'error'; message: string };

export function DeviceApproval({ initialCode }: { initialCode: string }) {
  const styles = useStyles2(getStyles);
  const [code, setCode] = useState(initialCode);
  const [state, setState] = useState<State>(initialCode ? { kind: 'loading' } : { kind: 'enter' });
  const [busy, setBusy] = useState(false);

  const load = useCallback(async (c: string) => {
    setState({ kind: 'loading' });
    try {
      setState({ kind: 'review', request: await lookupDevice(c) });
    } catch (e: any) {
      setState({ kind: 'error', message: e.message });
    }
  }, []);

  // The first lookup runs once for the code in the link; its result arrives asynchronously.
  useEffect(() => {
    if (!initialCode) {
      return;
    }
    let live = true;
    lookupDevice(initialCode)
      .then((request) => live && setState({ kind: 'review', request }))
      .catch((e: Error) => live && setState({ kind: 'error', message: e.message }));
    return () => {
      live = false;
    };
  }, [initialCode]);

  const decide = async (approve: boolean) => {
    if (state.kind !== 'review') {
      return;
    }
    setBusy(true);
    try {
      await decideDevice(state.request.userCode, approve);
      setState({ kind: 'done', approved: approve });
    } catch (e: any) {
      setState({ kind: 'error', message: e.message });
    } finally {
      setBusy(false);
    }
  };

  const user = config.bootData.user;

  switch (state.kind) {
    case 'loading':
      return <Text color="secondary">Loading…</Text>;

    case 'done':
      return state.approved ? (
        <Alert severity="success" title="Device approved">
          You can close this page and return to your terminal. To sign the device out later, open{' '}
          <a href="a/nethinwei-gfctl-app/devices">your devices</a>.
        </Alert>
      ) : (
        <Alert severity="info" title="Login denied">
          The device did not get access.
        </Alert>
      );

    case 'review': {
      const r = state.request;
      return (
        <div className={styles.card}>
          <Stack direction="column" gap={2}>
            <Text element="h3">A command-line client wants to use Grafana as you</Text>
            <div className={styles.code}>{r.userCode}</div>
            <dl className={styles.facts}>
              <dt>Device</dt>
              <dd>{r.hostname || 'unknown'} (reported by the device)</dd>
              <dt>Client</dt>
              <dd>{r.client || 'unknown'}</dd>
              <dt>Requested</dt>
              <dd>{dateTimeFormat(r.createdAt)}</dd>
              <dt>You are</dt>
              <dd>
                {user.name} ({user.login})
              </dd>
            </dl>
            <Alert severity="warning" title="Approve only a login you started yourself">
              Check that this code is the one shown in your terminal. The device gets all your Grafana permissions, in
              every organization you belong to, until you sign it out on the Devices page.
            </Alert>
            <Stack gap={1}>
              <Button onClick={() => decide(true)} disabled={busy}>
                Approve
              </Button>
              <Button variant="secondary" onClick={() => decide(false)} disabled={busy}>
                Deny
              </Button>
            </Stack>
          </Stack>
        </div>
      );
    }

    default:
      return (
        <div className={styles.card}>
          <Stack direction="column" gap={2}>
            {state.kind === 'error' && (
              <Alert severity="error" title="Cannot continue">
                {state.message}
              </Alert>
            )}
            <Field label="Code shown in your terminal">
              <Input
                value={code}
                placeholder="XXXX-XXXX"
                onChange={(e) => setCode(e.currentTarget.value)}
                onKeyDown={(e) => e.key === 'Enter' && code && load(code)}
              />
            </Field>
            <Stack gap={1}>
              <Button onClick={() => load(code)} disabled={!code}>
                Continue
              </Button>
              <LinkButton variant="secondary" href="a/nethinwei-gfctl-app/devices">
                Your devices
              </LinkButton>
            </Stack>
          </Stack>
        </div>
      );
  }
}

const getStyles = (theme: GrafanaTheme2) => ({
  card: css({
    maxWidth: 560,
    padding: theme.spacing(3),
    border: `1px solid ${theme.colors.border.weak}`,
    borderRadius: theme.shape.radius.default,
    background: theme.colors.background.primary,
  }),
  code: css({
    fontFamily: theme.typography.fontFamilyMonospace,
    fontSize: theme.typography.h1.fontSize,
    letterSpacing: '0.15em',
  }),
  facts: css({
    display: 'grid',
    gridTemplateColumns: 'max-content 1fr',
    gap: theme.spacing(0.5, 2),
    margin: 0,
    dt: { color: theme.colors.text.secondary },
    dd: { margin: 0 },
  }),
});
