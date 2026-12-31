CREATE TABLE settings (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  sending_enabled INTEGER NOT NULL DEFAULT 1,
  allowed_prefixes TEXT NOT NULL DEFAULT '+535',
  timezone TEXT NOT NULL DEFAULT 'America/Havana',
  otp_ttl_seconds INTEGER NOT NULL DEFAULT 300,
  otp_code_digits INTEGER NOT NULL DEFAULT 6,
  otp_max_attempts INTEGER NOT NULL DEFAULT 5,
  resend_cooldown_seconds INTEGER NOT NULL DEFAULT 60,
  max_otp_per_recipient_per_day INTEGER NOT NULL DEFAULT 10,
  global_daily_sms_limit INTEGER NOT NULL DEFAULT 0,
  global_daily_budget_cup REAL NOT NULL DEFAULT 0,
  sms_price_saldo REAL NOT NULL DEFAULT 1.0,
  saldo_price_cup REAL NOT NULL DEFAULT 1.0,
  allow_cross_app_fallback INTEGER NOT NULL DEFAULT 1,
  updated_at INTEGER NOT NULL
);
INSERT INTO settings (id, updated_at) VALUES (1, 0);

CREATE TABLE app_secrets (
  name TEXT PRIMARY KEY,
  value BLOB NOT NULL,
  created_at INTEGER NOT NULL
);

CREATE TABLE admins (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  username TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE sessions (
  token_hash TEXT PRIMARY KEY,
  admin_id INTEGER NOT NULL REFERENCES admins(id) ON DELETE CASCADE,
  csrf_token TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX idx_sessions_expires ON sessions(expires_at);

CREATE TABLE apps (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  api_key_hash TEXT NOT NULL UNIQUE,
  api_key_hint TEXT NOT NULL,
  is_active INTEGER NOT NULL DEFAULT 1,
  otp_ttl_seconds INTEGER,
  otp_max_attempts INTEGER,
  daily_sms_limit INTEGER NOT NULL DEFAULT 0,
  daily_budget_cup REAL NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE sms_templates (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  app_id INTEGER NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  purpose TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  UNIQUE (app_id, purpose)
);

CREATE TABLE devices (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'active', 'paused', 'revoked')),
  token_hash TEXT UNIQUE,
  pairing_code_hash TEXT,
  pairing_expires_at INTEGER,
  paired_at INTEGER,
  last_seen_at INTEGER,
  battery_level INTEGER,
  is_charging INTEGER,
  model TEXT NOT NULL DEFAULT '',
  android_version TEXT NOT NULL DEFAULT '',
  app_version TEXT NOT NULL DEFAULT '',
  max_inflight INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX idx_devices_pairing_hash ON devices(pairing_code_hash) WHERE pairing_code_hash IS NOT NULL;

CREATE TABLE sims (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  slot INTEGER NOT NULL CHECK (slot IN (0, 1)),
  phone_number TEXT UNIQUE,
  carrier TEXT NOT NULL DEFAULT '',
  is_present INTEGER NOT NULL DEFAULT 0,
  signal_level INTEGER NOT NULL DEFAULT 0,
  is_active INTEGER NOT NULL DEFAULT 0,
  daily_limit INTEGER NOT NULL DEFAULT 30,
  min_interval_seconds INTEGER NOT NULL DEFAULT 2,
  sms_cost_saldo_override REAL,
  saldo_price_cup_override REAL,
  titular_app_id INTEGER REFERENCES apps(id) ON DELETE SET NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  UNIQUE (device_id, slot)
);
CREATE UNIQUE INDEX idx_sims_titular_app ON sims(titular_app_id) WHERE titular_app_id IS NOT NULL;
CREATE INDEX idx_sims_device ON sims(device_id);

CREATE TABLE otp_requests (
  id TEXT PRIMARY KEY,
  app_id INTEGER NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  phone TEXT NOT NULL,
  purpose TEXT NOT NULL,
  template_id INTEGER REFERENCES sms_templates(id) ON DELETE SET NULL,
  reference TEXT NOT NULL DEFAULT '',
  idempotency_key TEXT NOT NULL,
  request_hash TEXT NOT NULL,
  code_digits INTEGER NOT NULL,
  code_hash TEXT NOT NULL,
  code_ciphertext TEXT,
  max_attempts INTEGER NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'verified', 'expired', 'locked', 'failed')),
  expires_at INTEGER NOT NULL,
  verified_at INTEGER,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  UNIQUE (app_id, idempotency_key)
);
CREATE INDEX idx_otp_phone_created ON otp_requests(phone, created_at);
CREATE INDEX idx_otp_app_created ON otp_requests(app_id, created_at);
CREATE INDEX idx_otp_status_expires ON otp_requests(status, expires_at);

CREATE TABLE sms_jobs (
  id TEXT PRIMARY KEY,
  otp_request_id TEXT NOT NULL UNIQUE REFERENCES otp_requests(id) ON DELETE CASCADE,
  app_id INTEGER NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  recipient TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'sent', 'delivered', 'failed')),
  sim_id INTEGER REFERENCES sims(id) ON DELETE SET NULL,
  device_id INTEGER REFERENCES devices(id) ON DELETE SET NULL,
  is_fallback INTEGER NOT NULL DEFAULT 0,
  cost_saldo REAL,
  cost_cup REAL,
  failure_stage TEXT,
  failure_code TEXT,
  sent_at INTEGER,
  delivered_at INTEGER,
  failed_at INTEGER,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX idx_jobs_app_created ON sms_jobs(app_id, created_at);
CREATE INDEX idx_jobs_created ON sms_jobs(created_at);
CREATE INDEX idx_jobs_sent_at ON sms_jobs(sent_at);
CREATE INDEX idx_jobs_app_sent_at ON sms_jobs(app_id, sent_at);
CREATE INDEX idx_jobs_sim_sent_at ON sms_jobs(sim_id, sent_at);
CREATE INDEX idx_jobs_status ON sms_jobs(status);

CREATE TABLE sms_attempts (
  id TEXT PRIMARY KEY,
  job_id TEXT NOT NULL REFERENCES sms_jobs(id) ON DELETE CASCADE,
  attempt_no INTEGER NOT NULL,
  sim_id INTEGER NOT NULL REFERENCES sims(id) ON DELETE CASCADE,
  device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  status TEXT NOT NULL CHECK (status IN ('offered', 'accepted', 'committed', 'started', 'sent', 'failed')),
  error_code TEXT,
  sent_result_code INTEGER,
  delivery_result_code INTEGER,
  created_at INTEGER NOT NULL,
  accepted_at INTEGER,
  committed_at INTEGER,
  started_at INTEGER,
  finished_at INTEGER,
  UNIQUE (job_id, attempt_no)
);
CREATE INDEX idx_attempts_job ON sms_attempts(job_id);
CREATE INDEX idx_attempts_sim_created ON sms_attempts(sim_id, created_at);
