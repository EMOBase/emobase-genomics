ALTER TABLE versions
    ADD COLUMN archived_at DATETIME     NULL AFTER updated_by,
    ADD COLUMN archived_by VARCHAR(255) NULL AFTER archived_at;
