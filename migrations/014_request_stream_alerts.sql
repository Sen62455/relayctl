ALTER TABLE alert_rules
    DROP CONSTRAINT alert_rules_stream_check;

ALTER TABLE alert_rules
    ADD CONSTRAINT alert_rules_stream_check
    CHECK (stream IS NULL OR stream IN ('health', 'resources', 'usage', 'requests'));
