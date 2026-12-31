package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// The lock keeps two servers that start together from creating the tables at the same time.
const schema = `
SELECT pg_advisory_xact_lock(7236);
CREATE TABLE IF NOT EXISTS places (
  id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  parent_id BIGINT REFERENCES places(id) ON DELETE SET NULL,
  kind      TEXT NOT NULL CHECK (kind IN ('site', 'building', 'floor', 'room', 'open')),
  name      TEXT NOT NULL CHECK (name <> ''),
  address   TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS cameras (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL CHECK (name <> ''),
  url          TEXT NOT NULL UNIQUE,
  username     TEXT NOT NULL,
  password_enc BYTEA NOT NULL,
  created_at   BIGINT NOT NULL,
  place_id     BIGINT REFERENCES places(id) ON DELETE SET NULL,
  mac          TEXT NOT NULL DEFAULT '', -- these two recognise the camera at a new address
  device_id    TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS users (
  id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  provider       TEXT NOT NULL CHECK (provider IN ('google', 'entra', 'email')),
  principal      TEXT NOT NULL, -- Google and email: lower-case address. Entra: object ID
  role           TEXT NOT NULL CHECK (role IN ('admin', 'operator', 'viewer')),
  name           TEXT NOT NULL,
  subject        TEXT, -- the provider's account ID, bound at the first sign-in
  limited        BOOLEAN NOT NULL DEFAULT FALSE, -- sees only what the access table lists
  ai_allowed     BOOLEAN NOT NULL DEFAULT FALSE, -- agreed that camera pictures go to the AI service
  totp_enc       BYTEA,
  totp_last_step BIGINT NOT NULL DEFAULT 0, -- 0 until the first code is accepted
  UNIQUE (provider, principal)
);
CREATE TABLE IF NOT EXISTS access (
  user_id   BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  place_id  BIGINT REFERENCES places(id) ON DELETE CASCADE,
  camera_id TEXT REFERENCES cameras(id) ON DELETE CASCADE,
  CHECK ((place_id IS NULL) <> (camera_id IS NULL))
);
CREATE INDEX IF NOT EXISTS access_user ON access(user_id);
CREATE TABLE IF NOT EXISTS sessions (
  token_hash  TEXT PRIMARY KEY,
  user_id     BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at  BIGINT NOT NULL,
  last_seen   BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS sessions_user ON sessions(user_id);
CREATE TABLE IF NOT EXISTS layouts (
  user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  layout  TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS events (
  id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  camera_id TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  kind      TEXT NOT NULL,
  at        BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS events_camera ON events(camera_id, id);
CREATE INDEX IF NOT EXISTS events_at ON events(at);
CREATE TABLE IF NOT EXISTS event_pictures (
  event_id BIGINT PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
  picture  BYTEA NOT NULL
);
CREATE TABLE IF NOT EXISTS subjects (
  id   BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('person', 'vehicle', 'pet', 'object')),
  name TEXT NOT NULL CHECK (name <> ''),
  note TEXT NOT NULL,
  auto BOOLEAN NOT NULL
);
CREATE TABLE IF NOT EXISTS labels (
  event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  subject_id BIGINT NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
  guess      BOOLEAN NOT NULL, -- true while only the AI thinks so
  PRIMARY KEY (event_id, subject_id)
);
CREATE INDEX IF NOT EXISTS labels_subject ON labels(subject_id);
CREATE TABLE IF NOT EXISTS samples ( -- outlives the event, which is deleted after a month
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  subject_id BIGINT NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
  event_id   BIGINT NOT NULL,
  camera_id  TEXT NOT NULL,
  at         BIGINT NOT NULL,
  picture    BYTEA NOT NULL,
  UNIQUE (subject_id, event_id)
);
CREATE TABLE IF NOT EXISTS watches (
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  kind       TEXT NOT NULL CHECK (kind IN ('door', 'shutter', 'light', 'delivery', 'person', 'route', 'laundry')),
  name       TEXT NOT NULL CHECK (name <> ''),
  camera_id  TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  from_camera_id TEXT REFERENCES cameras(id) ON DELETE CASCADE, -- route: where the walk starts; laundry: the camera that sees the rain
  minutes    BIGINT NOT NULL CHECK (minutes >= 0),
  from_time  TEXT NOT NULL, -- "22:00", or empty for all day
  to_time    TEXT NOT NULL,
  enabled    BOOLEAN NOT NULL,
  open_since BIGINT NOT NULL DEFAULT 0, -- 0 while closed or off
  checked_at BIGINT NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS alerts (
  id       BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  watch_id BIGINT NOT NULL REFERENCES watches(id) ON DELETE CASCADE,
  text     TEXT NOT NULL,
  at       BIGINT NOT NULL,
  taken_by BIGINT REFERENCES users(id) ON DELETE SET NULL,
  ended_at BIGINT NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS alerts_standing ON alerts(watch_id) WHERE ended_at = 0;
CREATE TABLE IF NOT EXISTS devices (
  token   TEXT PRIMARY KEY, -- Apple push token, or a browser's push address
  sandbox BOOLEAN NOT NULL,
  keys    TEXT NOT NULL DEFAULT '', -- to encrypt for a browser
  session TEXT NOT NULL REFERENCES sessions(token_hash) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS house (
  id  BIGINT PRIMARY KEY CHECK (id = 1), -- one server, one home
  map TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS scans ( -- 3D models that the map places
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  model      BYTEA NOT NULL,
  created_at BIGINT NOT NULL
);
CREATE TABLE IF NOT EXISTS ai ( -- set in the app instead of the environment
  id      BIGINT PRIMARY KEY CHECK (id = 1),
  key_enc BYTEA, -- NULL: only the model was chosen here
  model   TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS channels ( -- where alerts go besides phones and browsers
  kind       TEXT PRIMARY KEY CHECK (kind IN ('email', 'teams', 'discord')),
  target_enc BYTEA NOT NULL,
  is_on      BOOLEAN NOT NULL,
  language   TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS mailbox ( -- set in the app instead of the environment
  id           BIGINT PRIMARY KEY CHECK (id = 1),
  server       TEXT NOT NULL,
  username     TEXT NOT NULL,
  password_enc BYTEA NOT NULL,
  sender       TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS passkeys (
  id         BYTEA PRIMARY KEY,
  user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       TEXT NOT NULL CHECK (name <> ''),
  credential JSONB NOT NULL, -- the public key and how often it was used
  created_at BIGINT NOT NULL,
  used_at    BIGINT NOT NULL DEFAULT 0 -- 0: never yet
);
CREATE INDEX IF NOT EXISTS passkeys_user ON passkeys(user_id);
CREATE TABLE IF NOT EXISTS activity ( -- what people did, for admins; kept 90 days
  id       BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  user_id  BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  what     TEXT NOT NULL, -- a key of deeds
  about    TEXT NOT NULL, -- the camera, person or device by name
  at       BIGINT NOT NULL,
  ended_at BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS activity_user ON activity(user_id, id);
CREATE INDEX IF NOT EXISTS activity_at ON activity(at);
CREATE TABLE IF NOT EXISTS certificate ( -- for HTTPS, where the app has no proxy in front. The second hub shows the same one
  id          BIGINT PRIMARY KEY CHECK (id = 1),
  account_enc BYTEA NOT NULL, -- the key of the account at the authority
  domain      TEXT NOT NULL DEFAULT '',
  chain_enc   BYTEA, -- the certificate and its key, in PEM. NULL: none yet
  tried_at    BIGINT NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS address ( -- the domain follows the home's public address
  id         BIGINT PRIMARY KEY CHECK (id = 1),
  is_on      BOOLEAN NOT NULL,
  changed_at BIGINT NOT NULL -- 0: never yet
);
CREATE TABLE IF NOT EXISTS diagnosis ( -- the key that lets Claude read how the server is doing
  id         BIGINT PRIMARY KEY CHECK (id = 1),
  key_hash   TEXT NOT NULL,
  user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at BIGINT NOT NULL,
  used_at    BIGINT NOT NULL DEFAULT 0 -- 0: never yet
);
INSERT INTO address VALUES (1, false, 0) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS backup_plan ( -- when the server backs up by itself
  id      BIGINT PRIMARY KEY CHECK (id = 1),
  is_on   BOOLEAN NOT NULL,
  hour    BIGINT NOT NULL CHECK (hour BETWEEN 0 AND 23),
  weekday BIGINT NOT NULL CHECK (weekday BETWEEN -1 AND 6), -- 0: Sunday, -1: every day
  keep    BIGINT NOT NULL CHECK (keep BETWEEN 1 AND 90)
);
INSERT INTO backup_plan VALUES (1, true, 3, -1, 7) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS cloud ( -- where backups are sent too
  kind         TEXT PRIMARY KEY CHECK (kind IN ('google', 'onedrive', 's3')),
  account      TEXT NOT NULL,
  settings_enc BYTEA NOT NULL,
  sent_at      BIGINT NOT NULL DEFAULT 0, -- 0: never yet
  failed_at    BIGINT NOT NULL DEFAULT 0,
  fault        TEXT NOT NULL DEFAULT '', -- of the last try
  told         BOOLEAN NOT NULL DEFAULT false -- admins know of the fault
);
CREATE TABLE IF NOT EXISTS cloud_password ( -- opens the backups there
  id           BIGINT PRIMARY KEY CHECK (id = 1),
  password_enc BYTEA NOT NULL
);
CREATE TABLE IF NOT EXISTS questions (
  id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  text          TEXT NOT NULL CHECK (text <> ''),
  camera_id     TEXT REFERENCES cameras(id) ON DELETE CASCADE, -- NULL means every camera
  every_minutes BIGINT NOT NULL CHECK (every_minutes >= 0),
  answer        TEXT NOT NULL DEFAULT '',
  state         TEXT NOT NULL DEFAULT '',
  answered_at   BIGINT NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS camera_samples ( -- one line for each health check, kept 7 days
  camera_id TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  at        BIGINT NOT NULL,
  ms        BIGINT, -- to answer; NULL when it did not
  video     BIGINT, -- bits a second; NULL while unknown, as with the next two
  sent      BIGINT,
  received  BIGINT
);
CREATE INDEX IF NOT EXISTS camera_samples_camera ON camera_samples(camera_id);
CREATE INDEX IF NOT EXISTS camera_samples_at ON camera_samples(at);
CREATE TABLE IF NOT EXISTS snmp (
  camera_id    TEXT PRIMARY KEY REFERENCES cameras(id) ON DELETE CASCADE,
  settings_enc BYTEA NOT NULL
);
CREATE TABLE IF NOT EXISTS router (
  id           BIGINT PRIMARY KEY CHECK (id = 1),
  settings_enc BYTEA NOT NULL
);
CREATE TABLE IF NOT EXISTS flow_source ( -- the router that reports connections
  id       BIGINT PRIMARY KEY CHECK (id = 1),
  settings TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS flow_hours (hour BIGINT PRIMARY KEY); -- in which it did, so that silence is not taken for no traffic
CREATE TABLE IF NOT EXISTS flows (
  camera_id TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  hour      BIGINT NOT NULL, -- since 1970
  address   TEXT NOT NULL,
  sent      BIGINT NOT NULL,
  received  BIGINT NOT NULL,
  last      BIGINT NOT NULL,
  PRIMARY KEY (camera_id, hour, address)
);
CREATE INDEX IF NOT EXISTS flows_hour ON flows(hour);
CREATE TABLE IF NOT EXISTS sun_areas (
  camera_id TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  position  BIGINT NOT NULL,
  name      TEXT NOT NULL,
  x DOUBLE PRECISION NOT NULL, y DOUBLE PRECISION NOT NULL, w DOUBLE PRECISION NOT NULL, h DOUBLE PRECISION NOT NULL,
  PRIMARY KEY (camera_id, position)
);
CREATE TABLE IF NOT EXISTS sun_frames (
  camera_id TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  taken_at  BIGINT NOT NULL,
  grey      BYTEA NOT NULL,
  PRIMARY KEY (camera_id, taken_at)
);
CREATE TABLE IF NOT EXISTS upgrades ( -- of camera firmware, and who confirmed them
  id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  camera_id    TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  by_name      TEXT NOT NULL,
  from_version TEXT NOT NULL,
  to_version   TEXT NOT NULL,
  file         TEXT NOT NULL,
  state        TEXT NOT NULL CHECK (state IN ('running', 'done', 'failed')),
  message      TEXT NOT NULL DEFAULT '',
  started_at   BIGINT NOT NULL,
  ended_at     BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS upgrades_camera ON upgrades(camera_id, id);
CREATE TABLE IF NOT EXISTS firmware_checks ( -- what each camera last said about its firmware
  camera_id  TEXT PRIMARY KEY REFERENCES cameras(id) ON DELETE CASCADE,
  found      JSONB NOT NULL,
  told       TEXT NOT NULL, -- the new version the admins know about
  checked_at BIGINT NOT NULL
);
CREATE TABLE IF NOT EXISTS camera_options ( -- what each camera last said it can do
  camera_id  TEXT PRIMARY KEY REFERENCES cameras(id) ON DELETE CASCADE,
  list       JSONB NOT NULL,
  scanned_at BIGINT NOT NULL
);
CREATE TABLE IF NOT EXISTS sign_in ( -- set in the app instead of the environment
  provider   TEXT PRIMARY KEY CHECK (provider IN ('google', 'entra')),
  client_id  TEXT NOT NULL CHECK (client_id <> ''),
  secret_enc BYTEA NOT NULL,
  tenant     TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS imou ( -- the owner's app at Imou's Open Platform
  one        BOOLEAN PRIMARY KEY CHECK (one),
  app_id     TEXT NOT NULL,
  secret_enc BYTEA NOT NULL,
  region     TEXT NOT NULL,
  events     TEXT NOT NULL DEFAULT '', -- why Imou doesn't call this server, '' when it does
  public     TEXT NOT NULL DEFAULT '', -- the address it was given
  hook       TEXT NOT NULL DEFAULT ''  -- hash of the key in that address
);
CREATE TABLE IF NOT EXISTS imou_cameras (
  camera_id TEXT PRIMARY KEY REFERENCES cameras(id) ON DELETE CASCADE,
  device_id TEXT NOT NULL UNIQUE
);
CREATE TABLE IF NOT EXISTS tapo ( -- the TP-Link password a Tapo camera took
  camera_id    TEXT PRIMARY KEY REFERENCES cameras(id) ON DELETE CASCADE,
  password_enc BYTEA NOT NULL,
  at           BIGINT NOT NULL
);
CREATE TABLE IF NOT EXISTS xiaomi_accounts (
  id        TEXT PRIMARY KEY,
  token_enc BYTEA NOT NULL
);
CREATE TABLE IF NOT EXISTS xiaomi_cameras ( -- what go2rtc needs to bring a camera's video here
  camera_id TEXT PRIMARY KEY REFERENCES cameras(id) ON DELETE CASCADE,
  account   TEXT NOT NULL REFERENCES xiaomi_accounts(id) ON DELETE CASCADE,
  region    TEXT NOT NULL,
  did       TEXT NOT NULL UNIQUE,
  model     TEXT NOT NULL,
  address   TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS spokes ( -- other homes, each linked by a small program that calls this server
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  name       TEXT NOT NULL CHECK (name <> ''),
  place_id   BIGINT REFERENCES places(id) ON DELETE SET NULL,
  code_hash  TEXT UNIQUE, -- of the link that joins it; gone once used
  code_until BIGINT NOT NULL,
  token_hash TEXT UNIQUE,
  about      JSONB NOT NULL DEFAULT '{}', -- what the program said about its machine
  created_at BIGINT NOT NULL,
  joined_at  BIGINT NOT NULL DEFAULT 0,
  last_seen  BIGINT NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS home_rules ( -- what every other home follows, and what one of them does differently
  spoke_id BIGINT UNIQUE REFERENCES spokes(id) ON DELETE CASCADE, -- NULL: the common rules
  rules    JSONB NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS home_rules_common ON home_rules((TRUE)) WHERE spoke_id IS NULL;
CREATE TABLE IF NOT EXISTS fleet ( -- how the spokes are run; see nodes.go
  one       BOOLEAN PRIMARY KEY CHECK (one),
  by_itself BOOLEAN NOT NULL -- they get a new version without anybody asking
);
CREATE TABLE IF NOT EXISTS node_samples ( -- how the hub and the spokes were doing, kept 7 days
  spoke_id    BIGINT REFERENCES spokes(id) ON DELETE CASCADE, -- NULL: this server
  at          BIGINT NOT NULL,
  cpu         DOUBLE PRECISION, -- these three in percent; NULL: not known
  memory      DOUBLE PRECISION,
  disk        DOUBLE PRECISION,
  temperature DOUBLE PRECISION, -- °C
  delay       DOUBLE PRECISION, -- milliseconds there and back
  traffic     DOUBLE PRECISION  -- bits a second from there to here
);
CREATE INDEX IF NOT EXISTS node_samples_spoke ON node_samples(spoke_id, at);
CREATE INDEX IF NOT EXISTS node_samples_at ON node_samples(at);
CREATE TABLE IF NOT EXISTS gateways ( -- where the smart devices of a place connect, see gateways.go
  spoke_id     BIGINT UNIQUE REFERENCES spokes(id) ON DELETE CASCADE, -- NULL: this server
  is_on        BOOLEAN NOT NULL,
  password_enc BYTEA NOT NULL -- stays when it is off: the devices still know it
);
CREATE UNIQUE INDEX IF NOT EXISTS gateways_here ON gateways((TRUE)) WHERE spoke_id IS NULL;
ALTER TABLE gateways ADD COLUMN IF NOT EXISTS matter_enc BYTEA; -- the keys and devices of its Matter fabric; NULL until it is first used
ALTER TABLE gateways ADD COLUMN IF NOT EXISTS zigbee_enc BYTEA; -- the Zigbee network of our own driver: key, counter, devices
ALTER TABLE gateways ADD COLUMN IF NOT EXISTS zigbee_used BOOLEAN NOT NULL DEFAULT FALSE; -- an admin uses it, on whichever machine leads
CREATE TABLE IF NOT EXISTS sensors ( -- what the hub or a spoke watches at its place
  id       BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  spoke_id BIGINT REFERENCES spokes(id) ON DELETE CASCADE, -- NULL: this server
  name     TEXT NOT NULL CHECK (name <> ''),
  kind     TEXT NOT NULL CHECK (kind IN ('online', 'number')),
  mac      TEXT NOT NULL,
  address  TEXT NOT NULL,
  path     TEXT NOT NULL,
  field    TEXT NOT NULL,
  unit     TEXT NOT NULL,
  low      DOUBLE PRECISION, -- NULL: no limit
  high     DOUBLE PRECISION,
  state    TEXT NOT NULL DEFAULT '', -- of the last reading; '' before the first
  value    DOUBLE PRECISION,
  at       BIGINT NOT NULL DEFAULT 0,
  since    BIGINT NOT NULL DEFAULT 0 -- when it got into that state
);
CREATE INDEX IF NOT EXISTS sensors_spoke ON sensors(spoke_id);
CREATE TABLE IF NOT EXISTS sensor_readings ( -- kept 30 days
  sensor_id BIGINT NOT NULL REFERENCES sensors(id) ON DELETE CASCADE,
  at        BIGINT NOT NULL,
  value     DOUBLE PRECISION,
  state     TEXT NOT NULL,
  PRIMARY KEY (sensor_id, at)
);
CREATE INDEX IF NOT EXISTS sensor_readings_at ON sensor_readings(at);
CREATE TABLE IF NOT EXISTS gadgets ( -- lights, sirens and locks wired to a camera; an admin said what each one is
  id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  name        TEXT NOT NULL CHECK (name <> ''),
  kind        TEXT NOT NULL CHECK (kind IN ('light', 'siren', 'lock')),
  camera_id   TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  option_id   TEXT NOT NULL, -- the camera's own command, with its values for on and off
  on_value    TEXT NOT NULL,
  off_value   TEXT NOT NULL,
  is_on       BOOLEAN NOT NULL DEFAULT FALSE, -- as this server last left it: cameras don't say
  off_at      BIGINT NOT NULL DEFAULT 0, -- 0: stays on until somebody switches it off
  switched_at BIGINT NOT NULL DEFAULT 0,
  problem     TEXT NOT NULL DEFAULT '', -- of the last try
  UNIQUE (camera_id, option_id, on_value)
);
CREATE TABLE IF NOT EXISTS watch_gadgets ( -- what a watch switches on
  watch_id  BIGINT NOT NULL REFERENCES watches(id) ON DELETE CASCADE,
  gadget_id BIGINT NOT NULL REFERENCES gadgets(id) ON DELETE CASCADE,
  seconds   BIGINT NOT NULL CHECK (seconds > 0),
  PRIMARY KEY (watch_id, gadget_id)
);
CREATE INDEX IF NOT EXISTS watch_gadgets_gadget ON watch_gadgets(gadget_id);
CREATE TABLE IF NOT EXISTS rhythms ( -- of the people who turned it on themselves
  user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  since   BIGINT NOT NULL -- nothing before this is looked at
);
CREATE TABLE IF NOT EXISTS rhythm_cameras (
  user_id   BIGINT NOT NULL REFERENCES rhythms(user_id) ON DELETE CASCADE,
  camera_id TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  PRIMARY KEY (user_id, camera_id)
);
CREATE INDEX IF NOT EXISTS rhythm_cameras_camera ON rhythm_cameras(camera_id);
CREATE TABLE IF NOT EXISTS rhythm_viewers (
  user_id   BIGINT NOT NULL REFERENCES rhythms(user_id) ON DELETE CASCADE,
  viewer_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  PRIMARY KEY (user_id, viewer_id)
);
CREATE INDEX IF NOT EXISTS rhythm_viewers_viewer ON rhythm_viewers(viewer_id);
CREATE TABLE IF NOT EXISTS children ( -- small children the cameras look out for; see children.go
  subject_id     BIGINT PRIMARY KEY REFERENCES subjects(id) ON DELETE CASCADE,
  enabled        BOOLEAN NOT NULL,
  unseen_minutes BIGINT NOT NULL CHECK (unseen_minutes >= 0), -- 0: not told
  seen_from      TEXT NOT NULL,
  seen_to        TEXT NOT NULL,
  sleep_from     TEXT NOT NULL, -- empty: no hours of sleep
  sleep_to       TEXT NOT NULL,
  since          BIGINT NOT NULL, -- when it was last turned on
  agreed_by      TEXT NOT NULL -- who allowed the child's pictures to go to the AI service
);
CREATE TABLE IF NOT EXISTS child_cameras (
  subject_id BIGINT NOT NULL REFERENCES children(subject_id) ON DELETE CASCADE,
  camera_id  TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  role       TEXT NOT NULL CHECK (role IN ('inside', 'avoid', 'bedroom')),
  PRIMARY KEY (subject_id, camera_id)
);
CREATE INDEX IF NOT EXISTS child_cameras_camera ON child_cameras(camera_id);
CREATE TABLE IF NOT EXISTS child_sightings ( -- kept 7 days, their pictures 1 day
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  subject_id BIGINT NOT NULL REFERENCES children(subject_id) ON DELETE CASCADE,
  camera_id  TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  at         BIGINT NOT NULL,
  until      BIGINT NOT NULL,
  sure       BOOLEAN NOT NULL,
  company    TEXT NOT NULL CHECK (company IN ('', 'known', 'stranger', 'unclear')),
  held       BOOLEAN NOT NULL,
  adult_id   BIGINT REFERENCES subjects(id) ON DELETE SET NULL,
  picture    BYTEA
);
CREATE INDEX IF NOT EXISTS child_sightings_child ON child_sightings(subject_id, until);
CREATE INDEX IF NOT EXISTS child_sightings_camera ON child_sightings(camera_id);
CREATE INDEX IF NOT EXISTS child_sightings_adult ON child_sightings(adult_id);
CREATE TABLE IF NOT EXISTS child_looks (day TEXT PRIMARY KEY, looks BIGINT NOT NULL); -- questions to the AI service
CREATE TABLE IF NOT EXISTS covers ( -- when a camera was private, now and before; see privacy.go
  id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  camera_id TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  since     BIGINT NOT NULL,
  until     BIGINT NOT NULL, -- 0: until somebody opens it
  ended_at  BIGINT NOT NULL DEFAULT 0, -- 0: not yet
  by_name   TEXT NOT NULL,
  lens      TEXT NOT NULL DEFAULT '' CHECK (lens IN ('', 'sent', 'closed')) -- of a camera that can close its own
);
CREATE INDEX IF NOT EXISTS covers_camera ON covers(camera_id, since);
CREATE UNIQUE INDEX IF NOT EXISTS covers_standing ON covers(camera_id) WHERE ended_at = 0;
CREATE TABLE IF NOT EXISTS customers ( -- regulars who asked to be remembered; see automations.go
  id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  name      TEXT NOT NULL CHECK (name <> ''),
  note      TEXT NOT NULL,
  code      TEXT NOT NULL UNIQUE,
  agreed_at BIGINT NOT NULL,
  agreed_with TEXT NOT NULL -- the member of staff who asked
);
CREATE TABLE IF NOT EXISTS customer_faces ( -- numbers, no pictures; only of those who agreed; see faces.go
  id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  customer_id BIGINT NOT NULL REFERENCES customers(id) ON DELETE CASCADE,
  numbers_enc BYTEA NOT NULL,
  at          BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS customer_faces_customer ON customer_faces(customer_id);
CREATE TABLE IF NOT EXISTS subject_faces ( -- numbers, no pictures; only the household's who agreed; see people.go
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  subject_id BIGINT NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
  numbers_enc BYTEA NOT NULL,
  at         BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS subject_faces_subject ON subject_faces(subject_id);
CREATE SEQUENCE IF NOT EXISTS people_groups;
CREATE TABLE IF NOT EXISTS people ( -- somebody seen at an event; those who looked the same that day are one group
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  event_id   BIGINT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  camera_id  TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
  at         BIGINT NOT NULL,
  group_id   BIGINT NOT NULL,
  subject_id BIGINT REFERENCES subjects(id) ON DELETE SET NULL,
  by_face    BOOLEAN NOT NULL,
  sure       BOOLEAN NOT NULL DEFAULT FALSE, -- a person confirmed the name
  clear      BOOLEAN NOT NULL, -- the face was seen well
  size       BIGINT NOT NULL,
  look_enc   BYTEA, -- how they looked, compared for 18 hours and kept 3 days
  picture    BYTEA, -- kept 3 days
  UNIQUE (event_id, group_id)
);
CREATE INDEX IF NOT EXISTS people_group ON people(group_id);
CREATE INDEX IF NOT EXISTS people_at ON people(at);
CREATE INDEX IF NOT EXISTS people_camera ON people(camera_id);
CREATE INDEX IF NOT EXISTS people_subject ON people(subject_id);
CREATE TABLE IF NOT EXISTS subject_looks ( -- how the household looked on earlier days, numbers only; see people.go
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  subject_id BIGINT NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
  group_id   BIGINT NOT NULL,
  at         BIGINT NOT NULL,
  size       BIGINT NOT NULL,
  look_enc   BYTEA NOT NULL
);
CREATE INDEX IF NOT EXISTS subject_looks_subject ON subject_looks(subject_id);
CREATE TABLE IF NOT EXISTS people_setup (
  id    BIGINT PRIMARY KEY CHECK (id = 1),
  is_on BOOLEAN NOT NULL
);
CREATE TABLE IF NOT EXISTS automations (
  id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  name      TEXT NOT NULL CHECK (name <> ''),
  enabled   BOOLEAN NOT NULL,
  body      JSONB NOT NULL, -- when, ifs and thens
  hooks_enc BYTEA NOT NULL, -- the webhook addresses of the thens
  skips     JSONB NOT NULL DEFAULT '[]', -- when it is left out
  menu      BOOLEAN NOT NULL DEFAULT FALSE, -- has a place in the main menu
  asked_at  BIGINT NOT NULL DEFAULT 0, -- the last question to the AI service
  timed_at  BIGINT NOT NULL DEFAULT 0  -- the last start by the clock
);
CREATE TABLE IF NOT EXISTS automation_runs ( -- kept 30 days
  id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  automation_id BIGINT NOT NULL REFERENCES automations(id) ON DELETE CASCADE,
  event_id      BIGINT REFERENCES events(id) ON DELETE SET NULL,
  subject_id    BIGINT REFERENCES subjects(id) ON DELETE CASCADE,
  customer_id   BIGINT REFERENCES customers(id) ON DELETE CASCADE,
  at            BIGINT NOT NULL,
  about         TEXT NOT NULL,
  alert         TEXT NOT NULL DEFAULT '', -- which news it was, for a flow with more than one
  failed        TEXT NOT NULL DEFAULT '', -- what went wrong, one a line
  test          BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE INDEX IF NOT EXISTS automation_runs_automation ON automation_runs(automation_id, at);
CREATE INDEX IF NOT EXISTS automation_runs_event ON automation_runs(event_id);
CREATE INDEX IF NOT EXISTS automation_runs_subject ON automation_runs(subject_id);
CREATE INDEX IF NOT EXISTS automation_runs_customer ON automation_runs(customer_id);
CREATE TABLE IF NOT EXISTS counter_cards ( -- what the counter's screen shows; kept a day
  id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  automation_id BIGINT NOT NULL REFERENCES automations(id) ON DELETE CASCADE,
  customer_id   BIGINT REFERENCES customers(id) ON DELETE CASCADE,
  camera_id     TEXT REFERENCES cameras(id) ON DELETE CASCADE,
  text          TEXT NOT NULL,
  guess         BOOLEAN NOT NULL,
  at            BIGINT NOT NULL,
  until         BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS counter_cards_automation ON counter_cards(automation_id);
CREATE INDEX IF NOT EXISTS counter_cards_customer ON counter_cards(customer_id);
CREATE INDEX IF NOT EXISTS counter_cards_camera ON counter_cards(camera_id);
-- For a database from an earlier version, where the tables above are left as they were.
ALTER TABLE users ADD COLUMN IF NOT EXISTS ai_allowed BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE cameras ADD COLUMN IF NOT EXISTS mac TEXT NOT NULL DEFAULT '', ADD COLUMN IF NOT EXISTS device_id TEXT NOT NULL DEFAULT '';
ALTER TABLE cameras ADD COLUMN IF NOT EXISTS environment TEXT NOT NULL DEFAULT '' CHECK (environment IN ('', 'indoor', 'outdoor')); -- '': nobody has said
ALTER TABLE cameras ADD COLUMN IF NOT EXISTS spoke_id BIGINT -- the other home it is in, read from its address; see hub.go
  GENERATED ALWAYS AS (substring(url from '^[a-z]+://[0-9.]+\.s([0-9]+)\.spoke(?:[:/]|$)')::BIGINT) STORED;
ALTER TABLE devices ADD COLUMN IF NOT EXISTS keys TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN IF NOT EXISTS late_key TEXT; -- a home kept this one while it was cut off; its name there, so that it is saved once
CREATE UNIQUE INDEX IF NOT EXISTS events_late ON events(camera_id, late_key) WHERE late_key IS NOT NULL;
ALTER TABLE automation_runs ADD COLUMN IF NOT EXISTS late_key TEXT; -- as above: a spoke ran it alone
CREATE UNIQUE INDEX IF NOT EXISTS automation_runs_late ON automation_runs(automation_id, late_key) WHERE late_key IS NOT NULL;
ALTER TABLE address ADD COLUMN IF NOT EXISTS token_enc BYTEA; -- NULL: the environment's
ALTER TABLE users ADD COLUMN IF NOT EXISTS language TEXT NOT NULL DEFAULT '';
ALTER TABLE camera_options ADD COLUMN IF NOT EXISTS build TEXT NOT NULL DEFAULT ''; -- the server that read it
DROP TABLE IF EXISTS options_build;
ALTER TABLE watches DROP CONSTRAINT IF EXISTS watches_kind_check,
  ADD CONSTRAINT watches_kind_check CHECK (kind IN ('door', 'shutter', 'light', 'delivery', 'person', 'route', 'laundry'));
ALTER TABLE alerts ALTER COLUMN watch_id DROP NOT NULL, ADD COLUMN IF NOT EXISTS child_id BIGINT REFERENCES children(subject_id) ON DELETE CASCADE, -- an alert belongs to a watch or to a child
  ADD COLUMN IF NOT EXISTS kind TEXT, ADD COLUMN IF NOT EXISTS camera_id TEXT REFERENCES cameras(id) ON DELETE CASCADE; -- these two only for a child's
CREATE UNIQUE INDEX IF NOT EXISTS alerts_child ON alerts(child_id, kind, camera_id) WHERE ended_at = 0 AND child_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS alerts_camera ON alerts(camera_id);
ALTER TABLE customers ADD COLUMN IF NOT EXISTS face_agreed_at BIGINT NOT NULL DEFAULT 0, -- 0: not, apart from agreed_at
  ADD COLUMN IF NOT EXISTS face_agreed_with TEXT NOT NULL DEFAULT '';
ALTER TABLE subjects ADD COLUMN IF NOT EXISTS face_agreed_at BIGINT NOT NULL DEFAULT 0, ADD COLUMN IF NOT EXISTS face_agreed_with TEXT NOT NULL DEFAULT '';
ALTER TABLE cameras ADD COLUMN IF NOT EXISTS finds_people BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE subjects ADD COLUMN IF NOT EXISTS user_id BIGINT UNIQUE REFERENCES users(id) ON DELETE SET NULL, -- the admin who is this person
  ADD COLUMN IF NOT EXISTS me_by_clothes BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE customer_faces ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'taken'; -- always, so that both tables are read the same way
ALTER TABLE subject_faces ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'taken', -- taken | confirmed | learned, see learn.go
  ADD COLUMN IF NOT EXISTS group_id BIGINT NOT NULL DEFAULT 0; -- of people, where it was seen
CREATE TABLE IF NOT EXISTS people_answers ( -- whether a guess was right, when somebody said so; see learn.go
  id    BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  at    BIGINT NOT NULL,
  how   TEXT NOT NULL, -- as in people
  is_right BOOLEAN NOT NULL
);
CREATE INDEX IF NOT EXISTS people_answers_at ON people_answers(at);
ALTER TABLE people ADD COLUMN IF NOT EXISTS maybe_id BIGINT REFERENCES subjects(id) ON DELETE SET NULL; -- who looked like this on an earlier day; only shown, never used
ALTER TABLE people ADD COLUMN IF NOT EXISTS how TEXT NOT NULL DEFAULT '', -- where the name comes from: face | alike | clothes | earlier, see learn.go
  ADD COLUMN IF NOT EXISTS match REAL; -- how alike it was
ALTER TABLE people_answers ADD COLUMN IF NOT EXISTS match REAL, ADD COLUMN IF NOT EXISTS subject_id BIGINT REFERENCES subjects(id) ON DELETE SET NULL; -- whom the app guessed
CREATE INDEX IF NOT EXISTS people_answers_subject ON people_answers(subject_id);
CREATE INDEX IF NOT EXISTS people_maybe ON people(maybe_id);
ALTER TABLE spokes ADD COLUMN IF NOT EXISTS locked_at BIGINT NOT NULL DEFAULT 0; -- when an admin shut its machine out; 0: it may connect
ALTER TABLE spokes ADD COLUMN IF NOT EXISTS public_key TEXT UNIQUE; -- in the place of token_hash; the spoke alone has the private half
ALTER TABLE spokes ADD COLUMN IF NOT EXISTS system_update JSONB NOT NULL DEFAULT '{}'; -- as update, for the system on a memory card
ALTER TABLE spokes ADD COLUMN IF NOT EXISTS update JSONB NOT NULL DEFAULT '{}'; -- the last try to change its program, see nodes.go
ALTER TABLE events ADD COLUMN IF NOT EXISTS only_me BOOLEAN NOT NULL DEFAULT FALSE; -- nobody but admins who marked themselves, for certain
ALTER TABLE diagnosis ADD COLUMN IF NOT EXISTS step TEXT NOT NULL DEFAULT ''; -- how far the copied command came
ALTER TABLE sensors DROP CONSTRAINT IF EXISTS sensors_kind_check, ADD CONSTRAINT sensors_kind_check CHECK (kind IN ('online', 'number', 'device')),
  ADD COLUMN IF NOT EXISTS measures TEXT NOT NULL DEFAULT ''; -- of a device at the gateway
ALTER TABLE gadgets ALTER COLUMN camera_id DROP NOT NULL, ADD COLUMN IF NOT EXISTS device TEXT NOT NULL DEFAULT '', -- at a gateway, in the place of a camera; option_id is what it switches
  ADD COLUMN IF NOT EXISTS spoke_id BIGINT REFERENCES spokes(id) ON DELETE CASCADE, -- where that is; NULL: this server
  DROP CONSTRAINT IF EXISTS gadgets_on_one, ADD CONSTRAINT gadgets_on_one CHECK ((camera_id IS NULL) = (device <> ''));
CREATE UNIQUE INDEX IF NOT EXISTS gadgets_device ON gadgets(COALESCE(spoke_id, 0), device, option_id) WHERE device <> '';
CREATE INDEX IF NOT EXISTS gadgets_spoke ON gadgets(spoke_id);
ALTER TABLE gadgets DROP CONSTRAINT IF EXISTS gadgets_kind_check, ADD CONSTRAINT gadgets_kind_check CHECK (kind IN ('light', 'siren', 'lock', 'curtain'));
ALTER TABLE gadgets ADD COLUMN IF NOT EXISTS sure BOOLEAN NOT NULL DEFAULT FALSE; -- an admin said that it is a curtain
`

const (
	sessionIdle     = 30 * 24 * time.Hour
	sessionAbsolute = 90 * 24 * time.Hour
	startWait       = 30 * time.Second
)

var errNotFound = errors.New("not found")

type store struct {
	db    *sql.DB
	key   []byte
	aead  cipher.AEAD
	build string // which server this is, when it is not this program: a test

	lookLock sync.Mutex
	lookOf   map[int64][]float32 // of the people that looks returned last, by their id
}

type camera struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	URL              string `json:"url"`
	Username         string `json:"username"`
	Password         string `json:"-"`
	PlaceID          int64  `json:"placeId"` // 0 when in no place
	MAC              string `json:"-"`       // these two recognise the camera at a new address, "" while unknown
	DeviceID         string `json:"-"`
	Environment      string `json:"environment"`      // indoor | outdoor | "" while nobody has said
	EnvironmentGuess string `json:"environmentGuess"` // a suggestion while Environment is "", in the list only
	Offline          bool   `json:"offline"`          // this and Events are filled in for the list only
	Events           string `json:"events"`           // "" when events arrive, "failed" or "none" when this camera reports nothing
	Private          *cover `json:"private"`          // nil when anyone may look; in the list only
}

type role string

const (
	viewer   role = "viewer"
	operator role = "operator"
	admin    role = "admin"
)

var roleRank = map[role]int{viewer: 1, operator: 2, admin: 3}

// allows is false for any role it does not know.
func (r role) allows(min role) bool { return roleRank[r] > 0 && roleRank[r] >= roleRank[min] }

type user struct {
	ID           int64  `json:"id"`
	Provider     string `json:"provider"`
	Principal    string `json:"principal"`
	Role         role   `json:"role"`
	Name         string `json:"name"`
	Limited      bool   `json:"-"`
	Language     string `json:"-"` // of their notifications: vi | en | "" before they chose
	AIAllowed    bool   `json:"aiAllowed"`
	Protected    bool   `json:"protected"` // named in BV_ADMINS, so it cannot be changed in the app
	TOTPSecret   []byte `json:"-"`
	TOTPLastStep int64  `json:"-"`
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// openStore waits for the database, which may start together with this server.
func openStore(url string, key []byte) (*store, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	config, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	config.Tracer = queryTimer{}
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(20)
	db.SetConnMaxIdleTime(5 * time.Minute)
	for start, said := time.Now(), false; ; time.Sleep(50 * time.Millisecond) {
		if err = db.Ping(); err == nil || time.Since(start) > startWait {
			break
		}
		if !said {
			slog.Info("waiting for the database", "err", err)
			said = true
		}
	}
	if err == nil {
		_, err = db.Exec(schema)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	sortAgain(db)
	st := &store{db: db, key: key, aead: aead}
	if err := st.checkKey(); err != nil {
		db.Close()
		return nil, err
	}
	return st, nil
}

// sortAgain makes the indexes of names anew when the database has come to another edition of the rules for sorting: with a new
// PostgreSQL, or a copy that leads now on a machine with another one. An index in the old order would not find some names.
func sortAgain(db *sql.DB) {
	var name string
	err := db.QueryRow(`SELECT quote_ident(datname) FROM pg_database WHERE datname = current_database() AND datcollversion <> pg_database_collation_actual_version(oid)`).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err == nil {
		_, err = db.Exec(`REINDEX DATABASE ` + name)
	}
	if err == nil {
		_, err = db.Exec(`ALTER DATABASE ` + name + ` REFRESH COLLATION VERSION`)
	}
	if err != nil {
		slog.Error("indexes not made anew for the newer rules of sorting", "err", err) // and again at the next start
		return
	}
	slog.Info("indexes made anew for the newer rules of sorting")
}

// checkKey stops a server whose key does not fit the database, before it hands out errors one camera at a time.
func (s *store) checkKey() error {
	var sealed []byte
	err := s.db.QueryRow(`SELECT totp_enc FROM users WHERE totp_enc IS NOT NULL LIMIT 1`).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err == nil {
		_, err = s.open(sealed)
	}
	return err
}

func (s *store) seal(plain []byte) []byte {
	nonce := make([]byte, s.aead.NonceSize())
	rand.Read(nonce)
	return s.aead.Seal(nonce, nonce, plain, nil)
}

func (s *store) open(sealed []byte) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("encrypted value is too short")
	}
	plain, err := s.aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return nil, errors.New("cannot decrypt stored secret: was BV_SECRET_KEY changed?")
	}
	return plain, nil
}

func (s *store) cameras() ([]camera, error) {
	rows, err := s.db.Query(`SELECT id, name, url, username, COALESCE(place_id, 0), mac, device_id, environment FROM cameras ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []camera{}
	for rows.Next() {
		var c camera
		if err := rows.Scan(&c.ID, &c.Name, &c.URL, &c.Username, &c.PlaceID, &c.MAC, &c.DeviceID, &c.Environment); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *store) camera(id string) (camera, error) {
	c := camera{ID: id}
	var enc []byte
	err := s.db.QueryRow(`SELECT name, url, username, password_enc, COALESCE(place_id, 0), mac, device_id, environment FROM cameras WHERE id = $1`, id).
		Scan(&c.Name, &c.URL, &c.Username, &enc, &c.PlaceID, &c.MAC, &c.DeviceID, &c.Environment)
	if errors.Is(err, sql.ErrNoRows) {
		return c, errNotFound
	}
	if err != nil {
		return c, err
	}
	pw, err := s.open(enc)
	c.Password = string(pw)
	return c, err
}

func (s *store) saveCamera(c camera) error {
	_, err := s.db.Exec(`INSERT INTO cameras (id, name, url, username, password_enc, created_at, environment)
		VALUES ($1, $2, $3, $4, $5, $6, $7) -- a new camera is sorted by its name, a known one stays as people sorted it
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, url = excluded.url,
		  username = excluded.username, password_enc = excluded.password_enc,
		  mac = CASE WHEN cameras.url = excluded.url THEN cameras.mac ELSE '' END,
		  device_id = CASE WHEN cameras.url = excluded.url THEN cameras.device_id ELSE '' END`,
		c.ID, c.Name, c.URL, c.Username, s.seal([]byte(c.Password)), time.Now().Unix(), environmentOf(c.Name))
	return err
}

func (s *store) deleteCamera(id string) error {
	res, err := s.db.Exec(`DELETE FROM cameras WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

const userColumns = `u.id, u.provider, u.principal, u.role, u.name, u.limited, u.language, u.ai_allowed, u.totp_enc, u.totp_last_step`

// scanUser reads userColumns, and into more what the query asks for after them.
func (s *store) scanUser(row *sql.Row, more ...any) (user, error) {
	var u user
	var enc []byte
	err := row.Scan(append([]any{&u.ID, &u.Provider, &u.Principal, &u.Role, &u.Name, &u.Limited, &u.Language, &u.AIAllowed, &enc, &u.TOTPLastStep}, more...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return u, errNotFound
	}
	if err == nil && enc != nil {
		u.TOTPSecret, err = s.open(enc)
	}
	return u, err
}

func (s *store) users() ([]user, error) {
	rows, err := s.db.Query(`SELECT id, provider, principal, role, name, limited FROM users ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []user{}
	for rows.Next() {
		var u user
		if err := rows.Scan(&u.ID, &u.Provider, &u.Principal, &u.Role, &u.Name, &u.Limited); err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

func (s *store) userByID(id int64) (user, error) {
	return s.scanUser(s.db.QueryRow(`SELECT `+userColumns+` FROM users u WHERE u.id = $1`, id))
}

// putUser adds a person or changes the role of one already there.
func (s *store) putUser(provider, principal string, r role) error {
	_, err := s.db.Exec(`INSERT INTO users (provider, principal, role, name) VALUES ($1, $2, $3, $4)
		ON CONFLICT (provider, principal) DO UPDATE SET role = excluded.role`, provider, principal, r, principal)
	return err
}

func (s *store) deleteUser(id int64) error {
	_, err := s.db.Exec(`DELETE FROM users WHERE id = $1`, id)
	return err
}

// signIn returns the person an identity belongs to, or errNotFound if nobody added them. The
// provider's account ID is bound the first time, so a recycled email address does not inherit
// access. A person without an authenticator gets a secret, enrolled once a code is accepted.
func (s *store) signIn(provider, principal, subject, name string) (user, error) {
	secret := make([]byte, 20)
	rand.Read(secret)
	return s.scanUser(s.db.QueryRow(`UPDATE users AS u SET subject = $1, name = $2, totp_enc = COALESCE(totp_enc, $3)
		WHERE provider = $4 AND principal = $5 AND (subject IS NULL OR subject = $6)
		RETURNING id, provider, principal, role, name, limited, language, ai_allowed, totp_enc, totp_last_step`,
		subject, name, s.seal(secret), provider, principal, subject))
}

func (s *store) isMember(provider, principal string) (yes bool, err error) {
	err = s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM users WHERE provider = $1 AND principal = $2)`, provider, principal).Scan(&yes)
	return yes, err
}

// useTOTPStep marks a time step as used and reports false if it, or a later one, already was.
func (s *store) useTOTPStep(userID, step int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE users SET totp_last_step = $1 WHERE id = $2 AND totp_last_step < $3`, step, userID, step)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// resetMFA makes the user enrol an authenticator again, signs out all their devices and forgets their passkeys.
func (s *store) resetMFA(userID int64) error {
	if _, err := s.db.Exec(`DELETE FROM passkeys WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = $1`, userID); err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE users SET totp_enc = NULL, totp_last_step = 0 WHERE id = $1`, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func (s *store) createSession(userID int64) (string, error) {
	now := time.Now()
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE last_seen < $1 OR created_at < $2`,
		now.Add(-sessionIdle).Unix(), now.Add(-sessionAbsolute).Unix()); err != nil {
		return "", err
	}
	token := rand.Text() + rand.Text()
	_, err := s.db.Exec(`INSERT INTO sessions (token_hash, user_id, created_at, last_seen) VALUES ($1, $2, $3, $4)`,
		hashToken(token), userID, now.Unix(), now.Unix())
	return token, err
}

func (s *store) sessionUser(h string) (user, error) {
	now := time.Now()
	var old bool
	u, err := s.scanUser(s.db.QueryRow(`SELECT `+userColumns+`, s.last_seen < $4 FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.last_seen >= $2 AND s.created_at >= $3`,
		h, now.Add(-sessionIdle).Unix(), now.Add(-sessionAbsolute).Unix(), now.Add(-time.Hour).Unix()), &old)
	if err != nil || !old {
		return u, err
	}
	// One write an hour is enough for a 30-day idle limit.
	_, err = s.db.Exec(`UPDATE sessions SET last_seen = $1 WHERE token_hash = $2 AND last_seen < $3`,
		now.Unix(), h, now.Add(-time.Hour).Unix())
	return u, err
}

func (s *store) deleteSession(h string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = $1`, h)
	return err
}

const eventRetention = 30 * 24 * time.Hour

var keepPictures int64 = 600 << 20 // bytes; tests replace it

type event struct {
	ID         int64   `json:"id"`
	CameraID   string  `json:"cameraId"`
	CameraName string  `json:"cameraName"`
	Kind       string  `json:"kind"`
	At         int64   `json:"at"` // Unix seconds
	Picture    bool    `json:"picture"`
	Late       bool    `json:"late"`   // sent by another home after it was cut off
	OnlyMe     bool    `json:"onlyMe"` // nobody but an admin who marked themselves, so no alert was sent
	Labels     []label `json:"labels"`
}

func (s *store) addEvent(cameraID, kind string, at time.Time) (int64, error) {
	if _, err := s.db.Exec(`DELETE FROM events WHERE at < $1`, at.Add(-eventRetention).Unix()); err != nil {
		return 0, err
	}
	var id int64
	err := s.db.QueryRow(`INSERT INTO events (camera_id, kind, at) VALUES ($1, $2, $3) RETURNING id`, cameraID, kind, at.Unix()).Scan(&id)
	return id, err
}

// addEventPicture keeps what the camera saw, for the newest events only.
func (s *store) addEventPicture(id int64, picture []byte) error {
	if _, err := s.db.Exec(`DELETE FROM event_pictures WHERE event_id <= (SELECT max(event_id) FROM
		(SELECT event_id, sum(octet_length(picture)) OVER (ORDER BY event_id DESC) AS size FROM event_pictures) p WHERE size > $1)`,
		keepPictures-int64(len(picture))); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO event_pictures (event_id, picture) VALUES ($1, $2)`, id, picture)
	return err
}

func (s *store) eventPicture(id int64) (picture []byte, cameraID string, err error) {
	err = s.db.QueryRow(`SELECT p.picture, e.camera_id FROM event_pictures p JOIN events e ON e.id = p.event_id WHERE p.event_id = $1`, id).Scan(&picture, &cameraID)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return picture, cameraID, err
}

// eventFilter narrows the list; empty fields match everything.
type eventFilter struct {
	before       int64 // event ID
	until        int64 // Unix time
	camera, kind string
	scope        scope
	subject      int64 // 0 for any
	id           int64 // this one only; 0 for any
}

// events returns up to 50 events, newest first.
func (s *store) events(f eventFilter) ([]event, error) {
	// Only the conditions that are asked for: planning them all takes the database longer than finding the events.
	where, args := []string{"e.at < $1"}, []any{f.until}
	and := func(condition string, value any) {
		args = append(args, value)
		where = append(where, strings.ReplaceAll(condition, "?", "$"+strconv.Itoa(len(args))))
	}
	if f.before != math.MaxInt64 {
		and("COALESCE((e.at, e.id) < (SELECT at, id FROM events WHERE id = ?), e.id < ?)", f.before)
	}
	if f.camera != "" {
		and("e.camera_id = ?", f.camera)
	}
	if f.kind != "" {
		and("e.kind = ?", f.kind)
	}
	if !f.scope.all {
		and("e.camera_id = ANY(?)", f.scope.list())
	}
	if f.id != 0 {
		and("e.id = ?", f.id)
	}
	if f.subject != 0 {
		and("e.id IN (SELECT event_id FROM labels WHERE subject_id = ?)", f.subject)
	}
	rows, err := s.db.Query(`SELECT e.id, e.camera_id, c.name, e.kind, e.at, p.event_id IS NOT NULL, e.late_key IS NOT NULL, e.only_me
		FROM events e JOIN cameras c ON c.id = e.camera_id LEFT JOIN event_pictures p ON p.event_id = e.id
		WHERE `+strings.Join(where, " AND ")+` ORDER BY e.at DESC, e.id DESC LIMIT 50`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []event{}
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.ID, &e.CameraID, &e.CameraName, &e.Kind, &e.At, &e.Picture, &e.Late, &e.OnlyMe); err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, s.addLabels(list)
}

func (s *store) houseMap() ([]byte, error) {
	var raw []byte
	err := s.db.QueryRow(`SELECT map FROM house`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return raw, err
}

func (s *store) saveHouseMap(raw []byte) error {
	_, err := s.db.Exec(`INSERT INTO house (id, map) VALUES (1, $1) ON CONFLICT (id) DO UPDATE SET map = excluded.map`, string(raw))
	return err
}

func (s *store) addScan(model []byte) (id int64, err error) {
	err = s.db.QueryRow(`INSERT INTO scans (model, created_at) VALUES ($1, $2) RETURNING id`, model, time.Now().Unix()).Scan(&id)
	return id, err
}

func (s *store) scan(id int64) (model []byte, err error) {
	err = s.db.QueryRow(`SELECT model FROM scans WHERE id = $1`, id).Scan(&model)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return model, err
}

// dropScansExcept leaves the last hour alone: another admin may have sent a model and not saved the map yet.
func (s *store) dropScansExcept(ids []int64) error {
	_, err := s.db.Exec(`DELETE FROM scans WHERE id <> ALL($1) AND created_at < $2`, ids, time.Now().Add(-time.Hour).Unix())
	return err
}

func (s *store) questions() ([]question, error) {
	rows, err := s.db.Query(`SELECT id, text, COALESCE(camera_id, ''), every_minutes, answer, state, answered_at FROM questions ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []question{}
	for rows.Next() {
		var q question
		if err := rows.Scan(&q.ID, &q.Text, &q.CameraID, &q.EveryMinutes, &q.Answer, &q.State, &q.AnsweredAt); err != nil {
			return nil, err
		}
		list = append(list, q)
	}
	return list, rows.Err()
}

func (s *store) addQuestion(q question) error {
	_, err := s.db.Exec(`INSERT INTO questions (text, camera_id, every_minutes) VALUES ($1, NULLIF($2, ''), $3)`, q.Text, q.CameraID, q.EveryMinutes)
	return err
}

func (s *store) saveAnswer(q question) error {
	_, err := s.db.Exec(`UPDATE questions SET answer = $1, state = $2, answered_at = $3 WHERE id = $4`, q.Answer, q.State, q.AnsweredAt, q.ID)
	return err
}

func (s *store) deleteQuestion(id int64) error {
	_, err := s.db.Exec(`DELETE FROM questions WHERE id = $1`, id)
	return err
}

func (s *store) layout(userID int64) (layout, error) {
	var raw []byte
	err := s.db.QueryRow(`SELECT layout FROM layouts WHERE user_id = $1`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultLayout, nil
	}
	if err != nil {
		return layout{}, err
	}
	var l layout
	if err := json.Unmarshal(raw, &l); err != nil {
		return layout{}, err
	}
	if l.Since == 0 && slices.Equal(l.Home, firstHome) {
		l.Home = defaultLayout.Home
	}
	return l, nil
}

func (s *store) saveLayout(userID int64, raw []byte) error {
	_, err := s.db.Exec(`INSERT INTO layouts (user_id, layout) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET layout = excluded.layout`, userID, string(raw))
	return err
}

func (s *store) watches() ([]watch, error) {
	rows, err := s.db.Query(`SELECT id, kind, name, camera_id, COALESCE(from_camera_id, ''), minutes, from_time, to_time, enabled, open_since, checked_at,
		COALESCE((SELECT json_agg(json_build_object('gadget', gadget_id, 'seconds', seconds) ORDER BY gadget_id) FROM watch_gadgets g WHERE g.watch_id = watches.id), '[]')
		FROM watches ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []watch{}
	for rows.Next() {
		var w watch
		var switches []byte
		if err := rows.Scan(&w.ID, &w.Kind, &w.Name, &w.CameraID, &w.FromCameraID, &w.Minutes, &w.From, &w.To, &w.Enabled, &w.openSince, &w.checkedAt, &switches); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(switches, &w.Switches); err != nil {
			return nil, err
		}
		list = append(list, w)
	}
	return list, rows.Err()
}

// saveWatch starts a changed watch afresh, so its old alert cannot stand for the new settings.
func (s *store) saveWatch(w watch) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if w.ID == 0 {
		err = tx.QueryRow(`INSERT INTO watches (kind, name, camera_id, from_camera_id, minutes, from_time, to_time, enabled) VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, $7, $8) RETURNING id`,
			w.Kind, w.Name, w.CameraID, w.FromCameraID, w.Minutes, w.From, w.To, w.Enabled).Scan(&w.ID)
	} else {
		err = tx.QueryRow(`UPDATE watches SET kind = $1, name = $2, camera_id = $3, from_camera_id = NULLIF($4, ''), minutes = $5, from_time = $6, to_time = $7, enabled = $8, checked_at = 0 WHERE id = $9 RETURNING id`,
			w.Kind, w.Name, w.CameraID, w.FromCameraID, w.Minutes, w.From, w.To, w.Enabled, w.ID).Scan(&w.ID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	if w.Switches != nil {
		if _, err := tx.Exec(`DELETE FROM watch_gadgets WHERE watch_id = $1`, w.ID); err != nil {
			return err
		}
		for _, x := range w.Switches {
			if _, err := tx.Exec(`INSERT INTO watch_gadgets (watch_id, gadget_id, seconds) SELECT $1, id, $3 FROM gadgets WHERE id = $2 ON CONFLICT DO NOTHING`, w.ID, x.Gadget, x.Seconds); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.setOpenSince(w.ID, 0, time.Now())
}

func (s *store) deleteWatch(id int64) error {
	_, err := s.db.Exec(`DELETE FROM watches WHERE id = $1`, id)
	return err
}

// claimLook reports whether it is time to look again, and starts the wait for the next look.
func (s *store) claimLook(id int64, now time.Time, every time.Duration) (bool, error) {
	res, err := s.db.Exec(`UPDATE watches SET checked_at = $1 WHERE id = $2 AND checked_at <= $3`, now.Unix(), id, now.Add(-every).Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// setOpenSince records since when something is open; 0 means closed, which ends its alert.
func (s *store) setOpenSince(id, since int64, now time.Time) error {
	if _, err := s.db.Exec(`UPDATE watches SET open_since = $1 WHERE id = $2`, since, id); err != nil || since != 0 {
		return err
	}
	_, err := s.db.Exec(`UPDATE alerts SET ended_at = $1 WHERE watch_id = $2 AND ended_at = 0`, now.Unix(), id)
	return err
}

// addAlert returns 0 when this watch already has an alert that has not ended.
func (s *store) addAlert(w watch, text string, now time.Time) (id int64, err error) {
	err = s.db.QueryRow(`INSERT INTO alerts (watch_id, text, at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING RETURNING id`, w.ID, text, now.Unix()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return id, err
}

// endOldAlerts ends alerts about a moment, and forgets everything past the event retention.
func (s *store) endOldAlerts(before time.Time) error {
	_, err := s.db.Exec(`UPDATE alerts SET ended_at = at + $1 WHERE ended_at = 0 AND at < $2
		AND (child_id IS NOT NULL OR watch_id IN (SELECT id FROM watches WHERE kind IN ('delivery', 'person', 'route')))`, int64(alertFor.Seconds()), before.Unix())
	if err == nil {
		_, err = s.db.Exec(`DELETE FROM alerts WHERE at < $1`, before.Add(-eventRetention).Unix())
	}
	return err
}

const alertColumns = `a.id, COALESCE(a.watch_id, 0), a.text, COALESCE(a.kind, w.kind), c.id, c.name, COALESCE(w.from_camera_id, ''), a.at, COALESCE(a.taken_by, 0), COALESCE(u.name, ''), a.ended_at
	FROM alerts a LEFT JOIN watches w ON w.id = a.watch_id JOIN cameras c ON c.id = COALESCE(a.camera_id, w.camera_id) LEFT JOIN users u ON u.id = a.taken_by`

func scanAlert(row interface{ Scan(...any) error }) (alert, error) {
	var x alert
	err := row.Scan(&x.ID, &x.WatchID, &x.Text, &x.Kind, &x.CameraID, &x.CameraName, &x.FromCameraID, &x.At, &x.takenByID, &x.TakenBy, &x.EndedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return x, err
}

func (s *store) alerts() ([]alert, error) {
	rows, err := s.db.Query(`SELECT ` + alertColumns + ` ORDER BY a.id DESC LIMIT 30`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []alert{}
	for rows.Next() {
		x, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, x)
	}
	return list, rows.Err()
}

var errTaken = errors.New("alert already taken")

// takeAlert returns the alert, with errTaken when someone else was first.
func (s *store) takeAlert(id, userID int64) (alert, error) {
	res, err := s.db.Exec(`UPDATE alerts SET taken_by = $1 WHERE id = $2 AND (taken_by IS NULL OR taken_by = $3)`, userID, id, userID)
	if err != nil {
		return alert{}, err
	}
	n, _ := res.RowsAffected()
	x, err := scanAlert(s.db.QueryRow(`SELECT `+alertColumns+` WHERE a.id = $1`, id))
	if err == nil && n == 0 {
		err = errTaken
	}
	return x, err
}

// releaseAlert gives an alert back, if this person is the one who took it.
func (s *store) releaseAlert(id, userID int64) (alert, error) {
	res, err := s.db.Exec(`UPDATE alerts SET taken_by = NULL WHERE id = $1 AND taken_by = $2`, id, userID)
	if err != nil {
		return alert{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return alert{}, errNotFound
	}
	return scanAlert(s.db.QueryRow(`SELECT `+alertColumns+` WHERE a.id = $1`, id))
}

// addDevice ties a phone or browser to its session, so signing out also stops its notifications.
func (s *store) addDevice(d device, session string) error {
	if _, err := s.db.Exec(`DELETE FROM devices WHERE session = $1 AND token <> $2`, session, d.token); err != nil { // one phone, one address
		return err
	}
	_, err := s.db.Exec(`INSERT INTO devices (token, sandbox, keys, session) VALUES ($1, $2, $3, $4)
		ON CONFLICT (token) DO UPDATE SET sandbox = excluded.sandbox, keys = excluded.keys, session = excluded.session`, d.token, d.sandbox, d.keys, session)
	return err
}

func (s *store) devices(exceptUser int64) ([]device, error) {
	now := time.Now()
	rows, err := s.db.Query(`SELECT d.token, d.keys, d.sandbox, u.id, u.role, u.limited, u.language FROM devices d
		JOIN sessions s ON s.token_hash = d.session JOIN users u ON u.id = s.user_id
		WHERE s.user_id <> $1 AND s.last_seen >= $2 AND s.created_at >= $3`,
		exceptUser, now.Add(-sessionIdle).Unix(), now.Add(-sessionAbsolute).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []device
	for rows.Next() {
		var d device
		if err := rows.Scan(&d.token, &d.keys, &d.sandbox, &d.user.ID, &d.user.Role, &d.user.Limited, &d.user.Language); err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

func (s *store) removeDevices(session string) error {
	_, err := s.db.Exec(`DELETE FROM devices WHERE session = $1`, session)
	return err
}

func (s *store) removeDevice(token string) error {
	_, err := s.db.Exec(`DELETE FROM devices WHERE token = $1`, token)
	return err
}
