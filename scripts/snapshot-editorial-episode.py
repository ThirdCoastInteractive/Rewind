"""Export a private replay fixture from a self-hosted Compose installation."""

import argparse
import json
import os
from pathlib import Path
import subprocess
import uuid


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=uuid.UUID)
    parser.add_argument("outfile", type=Path)
    args = parser.parse_args()
    # The only SQL substitution is a parsed UUID. No secrets leave Postgres.
    sql = """BEGIN READ ONLY;
WITH source AS (select 'SOURCE_UUID'::uuid v), work AS (select p.* from stitch_projects p join stitch_source_coverage sc on p.id=sc.project_id where sc.video_id=(select v from source)), recordings as (select distinct v.id,v.title,v.duration_seconds,v.probe_data,v.uploader,v.upload_date from videos v join stitch_source_coverage sc on v.id=sc.video_id where sc.project_id in (select id from work))
SELECT jsonb_build_object(
'source',(select v from source),
'clips',(select jsonb_agg(a) from (select id,video_id,title,start_ts,end_ts,duration from clips where id in (select nullif(s->>'clip_id','')::uuid from work w cross join jsonb_array_elements(w.document->'segments') s)) a),
'videos',(select jsonb_agg(r) from recordings r),
'projects',(select jsonb_agg(p order by p.created_at) from (select id,title,document,format,quality,revision,review_status,review_note,review_note_version,review_response,review_response_revision,review_marks,archived_at,thumbnail_id,parent_project_id,upload_ready_revision,variants,youtube_chapters,created_at from work) p),
'covers',(select jsonb_agg(c) from (select t.project_id,t.id,t.spec,t.size_preset,t.name,t.rev,a.path,a.hash,a.id asset_id from stitch_thumbnails t join stitch_assets a on a.id=t.asset_id where t.project_id in (select id from work) and t.status='rendered')c),
'windows',(select jsonb_agg(w order by start_ts) from (select id,title,summary,start_ts,end_ts from context_windows where video_id=(select v from source) and not stale) w),
'breaks',(select jsonb_agg(b) from (select start_seconds,end_seconds from video_processing_deadzones where video_id=(select v from source))b),
'transcript',(select jsonb_build_object('lang',lang,'cues',cues,'text',text,'format',format) from video_transcripts where video_id=(select v from source) and lang='en' limit 1),
'faces',(select jsonb_agg(x) from (select sample_index,face_index,sample_ts,width,height,box,score,eligible from face_observations f join face_index_sets s on s.id=f.set_id where s.video_id=(select v from source) and active and not dismissed)x),
'model',(select to_jsonb(m) from embedding_models m join face_index_sets s on s.model_id=m.id where s.video_id=(select v from source) and s.active limit 1),
'edits',(select jsonb_agg(e) from (select project_id,revision,summary,before_document->'segments' as before_segments,after_document->'segments' as after_segments from stitch_edits where project_id in(select id from work) and before_document->'segments' is distinct from after_document->'segments') e)
);
ROLLBACK;""".replace("SOURCE_UUID", str(args.source))
    result = subprocess.run(
        ["docker", "compose", "exec", "-T", "postgres", "sh", "-c",
         'psql -X -qAt -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"'],
        input=sql.encode(), stdout=subprocess.PIPE, check=True,
    )
    data = json.loads(result.stdout)
    if not data.get("projects"):
        parser.error("No linked projects for this source")
    with os.fdopen(os.open(args.outfile, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), "wb") as output:
        output.write(result.stdout)
    print(f"Saved {len(data['projects'])} projects. Keep the private fixture out of version control.")


if __name__ == "__main__":
    main()
