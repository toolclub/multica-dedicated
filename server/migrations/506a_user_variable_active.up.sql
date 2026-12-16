-- One active value per (user, name); reconnecting overwrites in place.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_user_variable_active
    ON user_variable(user_id, name) WHERE status = 'active';
