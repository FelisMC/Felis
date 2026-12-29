-- failure_notice covers a streak of failed or missed runs: 'due' until its one mail is sent, then 'sent' until a run succeeds.
ALTER TABLE server_schedules
  ADD COLUMN failure_notice    text NOT NULL DEFAULT '' CHECK (failure_notice IN ('', 'due', 'sent')),
  ADD COLUMN failure_mailed_at timestamptz;
