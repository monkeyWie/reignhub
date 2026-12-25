package appdb

const schema = `
PRAGMA auto_vacuum=INCREMENTAL;
BEGIN IMMEDIATE;
CREATE TABLE IF NOT EXISTS settings (k TEXT PRIMARY KEY, v BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS agent_projects(provider TEXT,id TEXT,definition BLOB NOT NULL,PRIMARY KEY(provider,id)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS host_sessions(scope TEXT NOT NULL,id TEXT NOT NULL,value BLOB NOT NULL,PRIMARY KEY(scope,id));
CREATE TABLE IF NOT EXISTS directory_changes(seq INTEGER PRIMARY KEY AUTOINCREMENT,scope TEXT NOT NULL,id TEXT NOT NULL,value BLOB,deleted INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS changes_by_provider ON directory_changes(scope,seq);
CREATE TABLE IF NOT EXISTS command_receipts(owner TEXT,id TEXT,request BLOB NOT NULL,response BLOB,state TEXT NOT NULL,PRIMARY KEY(id)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS quota_sends(
 id TEXT PRIMARY KEY, command TEXT NOT NULL UNIQUE, provider TEXT NOT NULL, session TEXT NOT NULL,
 peer TEXT NOT NULL, grant_id TEXT NOT NULL, account_key TEXT NOT NULL,
 resets_at INTEGER NOT NULL, next_at INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
 status TEXT NOT NULL, preview TEXT NOT NULL, model TEXT NOT NULL, payload BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS quota_due ON quota_sends(status,next_at);
CREATE TABLE IF NOT EXISTS history_heads(env TEXT,provider TEXT,session TEXT,revision TEXT NOT NULL,metadata BLOB NOT NULL,PRIMARY KEY(env,provider,session)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS turns(env TEXT,provider TEXT,session TEXT,turn TEXT,position INTEGER NOT NULL,metadata BLOB NOT NULL,PRIMARY KEY(env,provider,session,turn),FOREIGN KEY(env,provider,session) REFERENCES history_heads(env,provider,session) ON DELETE CASCADE) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS messages(env TEXT,provider TEXT,session TEXT,turn TEXT,item TEXT,position INTEGER NOT NULL,value BLOB NOT NULL,PRIMARY KEY(env,provider,session,turn,item),FOREIGN KEY(env,provider,session,turn) REFERENCES turns(env,provider,session,turn) ON DELETE CASCADE) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS turn_order ON turns(env,provider,session,position);
CREATE INDEX IF NOT EXISTS message_order ON messages(env,provider,session,turn,position);
CREATE TABLE IF NOT EXISTS sessions(env TEXT,provider TEXT,id TEXT,value BLOB NOT NULL,PRIMARY KEY(env,provider,id)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS directory_heads(env TEXT,provider TEXT,epoch TEXT NOT NULL,cursor INTEGER NOT NULL,PRIMARY KEY(env,provider)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS removed_sessions(provider TEXT,session TEXT,PRIMARY KEY(provider,session)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS drafts(env TEXT,provider TEXT,session TEXT,text TEXT,model TEXT,base TEXT,PRIMARY KEY(env,provider,session)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS draft_references(env TEXT,provider TEXT,session TEXT,value BLOB NOT NULL,PRIMARY KEY(env,provider,session),FOREIGN KEY(env,provider,session) REFERENCES drafts(env,provider,session) ON DELETE CASCADE) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS draft_blobs(env TEXT,provider TEXT,session TEXT,hash TEXT,content BLOB NOT NULL,PRIMARY KEY(env,provider,session,hash)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS draft_files(env TEXT,provider TEXT,session TEXT,position INTEGER,name TEXT,mime TEXT,hash TEXT,size INTEGER,PRIMARY KEY(env,provider,session,position),FOREIGN KEY(env,provider,session,hash) REFERENCES draft_blobs(env,provider,session,hash)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS identities(service TEXT,role TEXT,value BLOB NOT NULL,PRIMARY KEY(service,role)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS host_grants(service TEXT,client TEXT,value BLOB NOT NULL,PRIMARY KEY(service,client)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS environments(env TEXT PRIMARY KEY,value BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS qent_state(scope TEXT PRIMARY KEY,revision INTEGER NOT NULL CHECK(revision > 0),value BLOB) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS environment_routes(peer TEXT PRIMARY KEY,env TEXT UNIQUE NOT NULL);
CREATE TABLE IF NOT EXISTS forgotten(env TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS swarm_profiles(
 id TEXT PRIMARY KEY, revision TEXT NOT NULL, env TEXT NOT NULL, name_key TEXT NOT NULL UNIQUE, definition BLOB NOT NULL);
CREATE TRIGGER IF NOT EXISTS guard_profiles BEFORE INSERT ON swarm_profiles WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TRIGGER IF NOT EXISTS guard_profile_edit BEFORE UPDATE ON swarm_profiles WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TABLE IF NOT EXISTS delegated_sessions(
 provider TEXT NOT NULL, session TEXT NOT NULL, PRIMARY KEY(provider,session)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS device_operations(
 id TEXT PRIMARY KEY, env TEXT NOT NULL, finished INTEGER NOT NULL, seq INTEGER NOT NULL, summary BLOB NOT NULL) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS device_operation_parent ON device_operations(
 json_extract(CAST(summary AS TEXT),'$.parentAgent'),json_extract(CAST(summary AS TEXT),'$.parentSession'),seq);
CREATE INDEX IF NOT EXISTS device_operation_sequence ON device_operations(seq);
CREATE INDEX IF NOT EXISTS device_operation_pending ON device_operations(finished) WHERE finished=0;
CREATE TRIGGER IF NOT EXISTS guard_device_operations BEFORE INSERT ON device_operations WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TABLE IF NOT EXISTS delegation_tasks(
 id TEXT PRIMARY KEY, env TEXT NOT NULL, agent TEXT NOT NULL, session TEXT NOT NULL,
 parent_agent TEXT NOT NULL, parent_session TEXT NOT NULL, parent_turn TEXT NOT NULL,
 digest BLOB NOT NULL CHECK(length(digest)=32), created INTEGER NOT NULL,
 state TEXT NOT NULL, delivery TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS delegation_nodes(
 task TEXT PRIMARY KEY REFERENCES delegation_tasks(id) ON DELETE CASCADE,
 metadata BLOB NOT NULL, pending BLOB, problem TEXT NOT NULL DEFAULT '') WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS delegation_continuations(
 task TEXT PRIMARY KEY REFERENCES delegation_tasks(id) ON DELETE CASCADE,
 previous_turn TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS delegation_settings(
 task TEXT PRIMARY KEY REFERENCES delegation_tasks(id) ON DELETE CASCADE,
 model TEXT NOT NULL, effort TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS delegation_model_names(
 task TEXT PRIMARY KEY REFERENCES delegation_tasks(id) ON DELETE CASCADE,
 name TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS delegation_profile_names(
 task TEXT PRIMARY KEY REFERENCES delegation_tasks(id) ON DELETE CASCADE,
 name TEXT NOT NULL) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS guard_delegation BEFORE INSERT ON delegation_tasks WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TRIGGER IF NOT EXISTS guard_environments BEFORE INSERT ON environments WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TRIGGER IF NOT EXISTS guard_history_heads BEFORE INSERT ON history_heads WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TRIGGER IF NOT EXISTS guard_sessions BEFORE INSERT ON sessions WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TRIGGER IF NOT EXISTS guard_directory_heads BEFORE INSERT ON directory_heads WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TRIGGER IF NOT EXISTS guard_drafts BEFORE INSERT ON drafts WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TRIGGER IF NOT EXISTS guard_draft_references BEFORE INSERT ON draft_references WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TRIGGER IF NOT EXISTS guard_draft_files BEFORE INSERT ON draft_files WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TRIGGER IF NOT EXISTS guard_draft_blobs BEFORE INSERT ON draft_blobs WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TABLE IF NOT EXISTS read_state(env TEXT,provider TEXT,session TEXT,kind TEXT,PRIMARY KEY(env,provider,session,kind)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS providers(env TEXT,provider TEXT,session TEXT,position INTEGER,value BLOB,PRIMARY KEY(env,provider,session,position)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS models(env TEXT,provider TEXT,session TEXT,position INTEGER,value BLOB,PRIMARY KEY(env,provider,session,position)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS approval_previews(env TEXT,provider TEXT,session TEXT,position INTEGER,value BLOB,PRIMARY KEY(env,provider,session,position)) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS guard_read_state BEFORE INSERT ON read_state WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TABLE IF NOT EXISTS download_cache(env TEXT,key TEXT,file TEXT NOT NULL,size INTEGER NOT NULL,touched INTEGER NOT NULL,PRIMARY KEY(env,key)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS download_lru ON download_cache(touched);
CREATE TRIGGER IF NOT EXISTS guard_download BEFORE INSERT ON download_cache WHEN EXISTS(SELECT 1 FROM forgotten WHERE env=NEW.env) BEGIN SELECT RAISE(ABORT,'environment forgotten'); END;
CREATE TABLE IF NOT EXISTS host_assets(id TEXT PRIMARY KEY,scope TEXT NOT NULL,value BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS host_input_sources(scope TEXT,sha256 TEXT,id TEXT NOT NULL REFERENCES host_assets(id) ON DELETE CASCADE,PRIMARY KEY(scope,sha256)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS host_uploads(id TEXT PRIMARY KEY,scope TEXT NOT NULL,created INTEGER NOT NULL,value BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS outgoing_messages(env TEXT,provider TEXT,session TEXT,id TEXT,ref TEXT,position INTEGER,value BLOB,PRIMARY KEY(env,provider,session,id,ref)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS outgoing_matches(env TEXT,provider TEXT,session TEXT,id TEXT,ref TEXT,position INTEGER,value BLOB,PRIMARY KEY(env,provider,session,id,ref)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS queued_messages(env TEXT,provider TEXT,session TEXT,id TEXT,ref TEXT,position INTEGER,value BLOB,PRIMARY KEY(env,provider,session,id,ref)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS message_anchors(env TEXT,provider TEXT,session TEXT,turn TEXT,item TEXT,row_id TEXT,preview TEXT,position INTEGER,PRIMARY KEY(env,provider,session,turn,item),FOREIGN KEY(env,provider,session,turn,item) REFERENCES messages(env,provider,session,turn,item) ON DELETE CASCADE) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS anchor_row ON message_anchors(env,provider,session,row_id);
CREATE VIRTUAL TABLE IF NOT EXISTS loaded_prompt_fts USING fts5(tokens, tokenize='ascii', content='', contentless_delete=1);
CREATE TABLE IF NOT EXISTS loaded_prompt_docs(
 id INTEGER PRIMARY KEY,env TEXT,provider TEXT,session TEXT,turn TEXT,item TEXT,
 UNIQUE(env,provider,session,turn,item),
 FOREIGN KEY(env,provider,session,turn,item) REFERENCES message_anchors ON DELETE CASCADE);
CREATE TRIGGER IF NOT EXISTS loaded_prompt_edit AFTER UPDATE OF value ON messages
 WHEN old.value IS NOT new.value AND EXISTS(SELECT 1 FROM loaded_prompt_docs WHERE
 (env,provider,session,turn,item)=(old.env,old.provider,old.session,old.turn,old.item))
 AND json_extract(CAST(old.value AS TEXT),'$.text') IS NOT json_extract(CAST(new.value AS TEXT),'$.text') BEGIN
 DELETE FROM loaded_prompt_docs WHERE (env,provider,session,turn,item)=(old.env,old.provider,old.session,old.turn,old.item);
END;
CREATE TRIGGER IF NOT EXISTS loaded_prompt_remove AFTER DELETE ON loaded_prompt_docs BEGIN
 DELETE FROM loaded_prompt_fts WHERE rowid=old.id;
END;
PRAGMA user_version=1;
COMMIT;`
