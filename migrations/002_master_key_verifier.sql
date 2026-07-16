CREATE TABLE master_key_verifier (
    id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    ciphertext bytea NOT NULL,
    data_nonce bytea NOT NULL,
    wrapped_dek bytea NOT NULL,
    wrap_nonce bytea NOT NULL,
    key_version integer NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (octet_length(ciphertext) >= 16),
    CHECK (octet_length(data_nonce) = 12),
    CHECK (octet_length(wrapped_dek) = 48),
    CHECK (octet_length(wrap_nonce) = 12),
    CHECK (key_version > 0)
);
