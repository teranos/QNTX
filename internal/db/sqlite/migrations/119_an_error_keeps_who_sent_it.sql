-- "so everything goes to QNTX, we make nice errors to send to Sentry"
--
-- 「[Claude] What the binary that sent an error to ix/sentry says of itself, as it last sent it: its」
-- 「[Claude] environment, its release and its server's name. Sentry is told these when the error goes」
-- 「[Claude] on, not the node's own. Empty for an error the node made itself.」
ALTER TABLE errors_kept ADD COLUMN sender_environment TEXT NOT NULL DEFAULT '';
ALTER TABLE errors_kept ADD COLUMN sender_release TEXT NOT NULL DEFAULT '';
ALTER TABLE errors_kept ADD COLUMN sender_server_name TEXT NOT NULL DEFAULT '';
