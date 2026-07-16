CREATE INDEX IF NOT EXISTS config_snapshot_diffs_previous_snapshot_idx
    ON config_snapshot_diffs (previous_snapshot_id)
    WHERE previous_snapshot_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS desired_state_templates_instance_idx
    ON desired_state_templates (instance_id)
    WHERE instance_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS config_drifts_snapshot_idx
    ON config_drifts (snapshot_id);

CREATE INDEX IF NOT EXISTS config_drifts_instance_idx
    ON config_drifts (instance_id);

CREATE INDEX IF NOT EXISTS maintenance_windows_instance_idx
    ON maintenance_windows (instance_id)
    WHERE instance_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS automation_suggestions_incident_idx
    ON automation_suggestions (incident_id)
    WHERE incident_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS automation_suggestions_instance_idx
    ON automation_suggestions (instance_id);

CREATE INDEX IF NOT EXISTS automation_suggestions_resource_idx
    ON automation_suggestions (resource_id);

CREATE INDEX IF NOT EXISTS automation_suggestions_change_idx
    ON automation_suggestions (change_id)
    WHERE change_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS governance_changes_incident_idx
    ON governance_changes (incident_id)
    WHERE incident_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS governance_changes_instance_idx
    ON governance_changes (instance_id);

CREATE INDEX IF NOT EXISTS governance_changes_resource_idx
    ON governance_changes (resource_id);

CREATE INDEX IF NOT EXISTS governance_changes_maintenance_window_idx
    ON governance_changes (maintenance_window_id)
    WHERE maintenance_window_id IS NOT NULL;

DROP INDEX IF EXISTS governance_changes_due_idx;

DROP INDEX IF EXISTS governance_changes_open_suggestion_idx;

CREATE UNIQUE INDEX governance_changes_open_suggestion_idx
    ON governance_changes (suggestion_id)
    WHERE suggestion_id IS NOT NULL
      AND status IN ('pending_approval', 'approved', 'scheduled', 'executing', 'rollback_pending');

CREATE INDEX governance_changes_due_idx
    ON governance_changes (COALESCE(scheduled_for, requested_at), requested_at, id)
    WHERE status IN ('approved', 'scheduled', 'executing', 'rollback_pending');
