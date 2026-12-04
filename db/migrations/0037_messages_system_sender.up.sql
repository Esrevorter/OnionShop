-- 0037_messages_system_sender.up.sql
ALTER TABLE messages ALTER COLUMN sender_id DROP NOT NULL;
UPDATE messages SET sender_id=NULL WHERE audience IS NOT NULL AND sender_id IS NOT NULL;
