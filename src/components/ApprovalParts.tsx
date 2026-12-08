import { css } from '@emotion/css';
import React, { useState } from 'react';

import { dateTimeFormat, GrafanaTheme2 } from '@grafana/data';
import { config } from '@grafana/runtime';
import { Alert, Button, Field, Input, LinkButton, Stack, Text, useStyles2 } from '@grafana/ui';

import { DeviceRequest } from '../api';

export type ApprovalState =
  | { kind: 'enter' }
  | { kind: 'loading' }
  | { kind: 'review'; request: DeviceRequest }
  | { kind: 'done'; approved: boolean }
  | { kind: 'error'; message: string };

interface LoginRequestProps {
  request: DeviceRequest;
  busy: boolean;
  onDecide: (approve: boolean) => void;
}

/** A pending login: the code to compare, where it comes from, and the decision buttons. */
export function LoginRequest({ request, busy, onDecide }: LoginRequestProps) {
  const styles = useStyles2(getStyles);
  const user = config.bootData.user;
  return (
    <div className={styles.card}>
      <Stack direction="column" gap={2}>
        <Text element="h3">A command-line client wants to use Grafana as you</Text>
        <div className={styles.code}>{request.userCode}</div>
        <dl className={styles.facts}>
          <dt>Device</dt>
          <dd>{request.hostname || 'unknown'} (reported by the device)</dd>
          <dt>Client</dt>
          <dd>{request.client || 'unknown'}</dd>
          <dt>Requested</dt>
          <dd>{dateTimeFormat(request.createdAt)}</dd>
          <dt>You are</dt>
          <dd>
            {user.name} ({user.login})
          </dd>
        </dl>
        <Alert severity="warning" title="Approve only a login you started yourself">
          Check that this code is the one shown in your terminal. The device gets all your Grafana permissions, in every
          organization you belong to, until you sign it out on the Devices page.
        </Alert>
        <Stack gap={1}>
          <Button onClick={() => onDecide(true)} disabled={busy}>
            Approve
          </Button>
          <Button variant="secondary" onClick={() => onDecide(false)} disabled={busy}>
            Deny
          </Button>
        </Stack>
      </Stack>
    </div>
  );
}

interface CodeFormProps {
  initialCode: string;
  error: string;
  onSubmit: (code: string) => void;
}

/** Asks for the code when the link did not carry one, or after an error. */
export function CodeForm({ initialCode, error, onSubmit }: CodeFormProps) {
  const styles = useStyles2(getStyles);
  const [code, setCode] = useState(initialCode);
  return (
    <div className={styles.card}>
      <Stack direction="column" gap={2}>
        {error && (
          <Alert severity="error" title="Cannot continue">
            {error}
          </Alert>
        )}
        <Field label="Code shown in your terminal">
          <Input
            value={code}
            placeholder="XXXX-XXXX"
            onChange={(e) => setCode(e.currentTarget.value)}
            onKeyDown={(e) => e.key === 'Enter' && code && onSubmit(code)}
          />
        </Field>
        <Stack gap={1}>
          <Button onClick={() => onSubmit(code)} disabled={!code}>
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
