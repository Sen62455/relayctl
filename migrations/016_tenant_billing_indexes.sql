DROP INDEX IF EXISTS tenant_budgets_instance_idx;

CREATE INDEX management_approvals_instance_status_requested_idx
    ON management_approvals (instance_id, status, requested_at DESC);
