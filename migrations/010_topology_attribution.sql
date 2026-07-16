ALTER TABLE instance_relationships
    ADD COLUMN enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN traffic_share_percent numeric(5, 2) NOT NULL DEFAULT 100,
    ADD COLUMN notes text NOT NULL DEFAULT '',
    ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now(),
    ADD CONSTRAINT instance_relationships_traffic_share_check
        CHECK (traffic_share_percent > 0 AND traffic_share_percent <= 100),
    ADD CONSTRAINT instance_relationships_notes_check
        CHECK (char_length(notes) <= 500),
    ADD CONSTRAINT instance_relationships_endpoint_shape_check
        CHECK (relationship = 'routes_to' OR source_resource_id IS NULL);

CREATE INDEX instance_relationships_active_source_idx
    ON instance_relationships (source_instance_id, relationship, source_resource_id)
    WHERE enabled;

