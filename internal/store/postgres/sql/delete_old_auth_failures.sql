-- args: cutoff (deletes failed_at <= cutoff)
DELETE FROM auth_failures WHERE failed_at <= ?
