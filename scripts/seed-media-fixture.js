#!/usr/bin/env node
// Public metadata only. Asset bytes are mounted separately, read-only.
import { readFileSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
const url = new URL(process.env.CAPTURE_DATABASE_URL || '');
if (!['localhost', '127.0.0.1'].includes(url.hostname) || url.port !== '15439' || !['/rewind_test','/rewind_capture_v030'].includes(url.pathname) || process.env.CAPTURE_FIXTURE !== 'rewind-redesign-media') throw new Error('Seed requires the explicitly selected disposable rewind_test or rewind_capture_v030 fixture at localhost:15439.');
const metadata = JSON.parse(readFileSync('tests/fixtures/media/selected-public-metadata.json', 'utf8'));
const payload = JSON.stringify(metadata).replaceAll("'", "''");
const sql = `BEGIN;
DO $$ BEGIN IF current_database() <> '${url.pathname.slice(1)}' THEN RAISE EXCEPTION 'disposable fixture only'; END IF; END $$;
CREATE TEMP TABLE media_fixture_source(data jsonb);
INSERT INTO media_fixture_source VALUES ('${payload}'::jsonb);
INSERT INTO channels(id,platform,identity_key,uploader,canonical_url)
SELECT x.id,x.platform,x.identity_key,x.uploader,x.canonical_url FROM media_fixture_source s,LATERAL jsonb_populate_recordset(NULL::channels,s.data->'channels') x ON CONFLICT(id) DO NOTHING;
INSERT INTO videos(id,src,title,uploader,uploader_id,channel_id,channel_row_id,upload_date,duration_seconds,view_count,like_count,media,archived_by,tenant_id)
SELECT x.id,x.src,x.title,x.uploader,x.uploader_id,x.channel_id,x.channel_row_id,x.upload_date,x.duration_seconds,x.view_count,x.like_count,'metadata',(SELECT id FROM users WHERE user_name='e2e_test'),'00000000-0000-0000-0000-000000000000'::uuid
FROM media_fixture_source s,LATERAL jsonb_populate_recordset(NULL::videos,s.data->'videos') x ON CONFLICT(id) DO NOTHING;
COMMIT;`;
let result = spawnSync(process.env.PSQL_PATH || 'psql', ['--no-psqlrc', '--set=ON_ERROR_STOP=1', '--dbname', url.toString()], { input: sql, encoding: 'utf8', windowsHide: true });
if (result.error?.code === 'ENOENT' && !process.env.PSQL_PATH) {
  result = spawnSync('docker', ['compose', '-f', 'docker-compose.integration.yml', 'exec', '-T', 'postgres', 'psql', '--no-psqlrc', '-U', 'rewind_test', '-d', url.pathname.slice(1), '--set=ON_ERROR_STOP=1'], { input: sql, encoding: 'utf8', windowsHide: true });
}
if (result.status !== 0) throw new Error('Disposable metadata seed failed; inspect the local database configuration.');
console.log('Selected public metadata seeded; existing media paths and source rows preserved.');
