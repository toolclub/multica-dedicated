CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_user_variable_reveal_user
    ON user_variable_reveal(user_id, revealed_at DESC);
