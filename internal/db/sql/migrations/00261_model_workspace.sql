-- +goose Up
DROP INDEX model_operation_active;
CREATE UNIQUE INDEX model_operation_active ON model_operations(runtime,model) WHERE status IN ('queued','running','paused');
CREATE TABLE model_preferences (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 settings jsonb NOT NULL DEFAULT '{}', revision bigint NOT NULL DEFAULT 0,
 updated_by uuid REFERENCES users(id) ON DELETE SET NULL, updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO model_preferences DEFAULT VALUES;
CREATE TABLE model_hardware_scans (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, fingerprint text NOT NULL,
 observed_at timestamptz NOT NULL DEFAULT now(), hardware jsonb NOT NULL,
 requested_by uuid REFERENCES users(id) ON DELETE SET NULL
);
CREATE TABLE model_benchmarks (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), requested_by uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 model text NOT NULL, digest text NOT NULL, fingerprint text NOT NULL, level text NOT NULL CHECK(level IN ('compatibility','performance','editorial')),
 status text NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','running','completed','failed','cancelled')),
 config jsonb NOT NULL DEFAULT '{}', metrics jsonb NOT NULL DEFAULT '{}', error text NOT NULL DEFAULT '',
 lease uuid, lease_until timestamptz, attempts int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX model_benchmark_unique_active ON model_benchmarks(model,level) WHERE status IN ('queued','running');
CREATE INDEX model_benchmark_history ON model_benchmarks(created_at DESC);
-- +goose Down
DROP INDEX model_operation_active;
UPDATE model_operations SET status='interrupted' WHERE status='paused';
CREATE UNIQUE INDEX model_operation_active ON model_operations(runtime,model) WHERE status IN ('queued','running');
DROP TABLE model_benchmarks, model_hardware_scans, model_preferences;
