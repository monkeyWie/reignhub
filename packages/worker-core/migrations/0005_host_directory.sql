ALTER TABLE devices ADD COLUMN directory_revision INTEGER NOT NULL DEFAULT 0;
CREATE TRIGGER pairing_request_directory AFTER INSERT ON pairings BEGIN
  UPDATE devices SET directory_revision = directory_revision + 1 WHERE id = NEW.host;
END;
