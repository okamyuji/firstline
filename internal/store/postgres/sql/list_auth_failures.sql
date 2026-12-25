-- args: scope, cutoff (lists failed_at > cutoff, oldest first)
SELECT subject, ip, failed_at FROM auth_failures WHERE scope = ? AND failed_at > ? ORDER BY failed_at
