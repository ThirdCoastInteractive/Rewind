package editorial

import (
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"strings"
	"thirdcoast.systems/rewind/internal/db"
)

func Defaults() M {
	return M{
		"shorts_min": 8, "shorts_max": 12, "seconds_min": 75, "seconds_max": 150,
		"extended": true, "tangents": true, "commentary": true, "watch_alongs": true, "captions": true, "avoid_spoilers": true,
		"title_style": "Curiosity-driven", "thumbnail_style": "Expressive photo and complementary text",
		"longform": "Complete stories and extended commentary, informed by approved examples", "censor": "Inherit show settings", "critical_footage": "Keep the material needed for criticism and commentary",
	}
}
func preferences(overrides M) error {
	defs := Defaults()
	for k, v := range overrides {
		d, ok := defs[k]
		if !ok {
			return fmt.Errorf("unknown preference %s", k)
		}
		if v == nil {
			continue
		}
		switch d.(type) {
		case int:
			n, yes := v.(float64)
			if !yes || n < 1 || n > 1000 || float64(int(n)) != n {
				return fmt.Errorf("%s must be a positive integer", k)
			}
		case bool:
			if _, ok = v.(bool); !ok {
				return fmt.Errorf("%s needs a boolean", k)
			}
		case string:
			if s, ok := v.(string); !ok || strings.TrimSpace(s) == "" || len(s) > 1500 {
				return fmt.Errorf("invalid text for %s", k)
			}
		}
	}
	for _, p := range []string{"shorts", "seconds"} {
		lo, a := overrides[p+"_min"].(float64)
		hi, b := overrides[p+"_max"].(float64)
		if a && b && lo > hi {
			return errors.New("minimum exceeds maximum")
		}
	}
	return nil
}
func (r *request) target() error {
	if r.Scope == "" {
		r.Scope = "installation"
	}
	if r.Scope == "installation" {
		r.Target = "default"
		return nil
	}
	if r.Scope == "preset" && len(strings.TrimSpace(r.Target)) > 0 && len(r.Target) <= 100 {
		return nil
	}
	if contains([]string{"creator", "channel", "show"}, r.Scope) && id(r.Target).Valid {
		return nil
	}
	return errors.New("use installation, creator, show, channel or a named preset")
}
func (r *request) latest(scope, target string) (M, int64, error) {
	row, e := r.q.EditorialProfile(r, &db.EditorialProfileParams{Scope: scope, Target: target})
	if errors.Is(e, pgx.ErrNoRows) {
		return M{}, 0, nil
	}
	if e != nil {
		return nil, 0, e
	}
	return object(row.ValuesJson), row.Revision, nil
}
func merge(m, delta M) {
	for k, v := range delta {
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
}
func (r *request) resolved() (M, error) {
	if r.Job != "" && !r.Refresh {
		j, e := r.job()
		if e != nil {
			return nil, e
		}
		p, _ := j["profile"].(M)
		return p, nil
	}
	if r.Video != "" {
		vid := id(r.Video)
		v, e := r.q.EditorialSource(r, vid)
		if e != nil {
			return nil, e
		}
		if v.ChannelRowID.Valid {
			r.Channel = v.ChannelRowID.String()
			ch, e := r.q.GetChannel(r, v.ChannelRowID)
			if e != nil {
				return nil, e
			}
			if ch.CreatorID.Valid {
				r.Creator = ch.CreatorID.String()
			}
		}
		shows, e := r.q.ListEffectiveVideoShows(r, vid)
		if e != nil {
			return nil, e
		}
		for _, s := range shows {
			if s.Source != "channel" && r.Show == "" {
				r.Show = s.ShowCreatorID.String()
			}
		}
	}
	if e := r.target(); e != nil {
		return nil, e
	}
	values := object(data(Defaults()))
	origins := M{}
	versions := M{}
	for k := range values {
		origins[k] = "default"
	}
	var current int64
	var local M
	for _, pair := range [][2]string{{"installation", "default"}, {"creator", r.Creator}, {"show", r.Show}, {"channel", r.Channel}, {"preset", r.Preset}} {
		scope, target := pair[0], pair[1]
		if target == "" && scope == r.Scope {
			target = r.Target
		}
		if target == "" {
			continue
		}
		delta, rev, e := r.latest(scope, target)
		if e != nil {
			return nil, e
		}
		if scope == "preset" && r.Preset != "" && rev == 0 {
			return nil, Missing
		}
		if scope == r.Scope && target == r.Target {
			current = rev
			local = delta
		}
		versions[scope+":"+target] = rev
		for k, v := range delta {
			if v != nil {
				values[k] = v
				origins[k] = scope + ":" + target
			}
		}
	}
	for k, v := range r.Values {
		if v != nil {
			values[k] = v
			origins[k] = "assignment"
		}
	}
	if e := preferences(values); e != nil {
		return nil, e
	}
	return M{"values": values, "origins": origins, "revisions": versions, "revision": current, "overrides": local, "scope": r.Scope, "target": r.Target, "preset": r.Preset, "show_id": r.Show, "creator_id": r.Creator, "channel_id": r.Channel, "human_review": true, "automatic_publication": false, "automatic_start": false}, nil
}
func (r *request) profile() (M, error) {
	if r.op == "get_clipping_profile" {
		return r.resolved()
	}
	if r.op == "list_clipping_profiles" {
		rows, e := r.list("SELECT to_jsonb(x) FROM (SELECT DISTINCT ON(scope,target) * FROM editorial_profiles ORDER BY scope,target,revision DESC LIMIT $1 OFFSET $2)x", r.Limit, r.Offset)
		return M{"items": rows}, e
	}
	if e := r.target(); e != nil {
		return nil, e
	}
	if r.op == "get_profile_history" {
		rows, e := r.list("SELECT to_jsonb(x) FROM editorial_profiles x WHERE scope=$1 AND target=$2 ORDER BY revision DESC LIMIT $3 OFFSET $4", r.Scope, r.Target, r.Limit, r.Offset)
		return M{"items": rows}, e
	}
	if e := preferences(r.Values); e != nil {
		return nil, e
	}
	if r.op == "propose_profile_change" {
		proposal := M{"values": r.Values, "scope": r.Scope, "target": r.Target}
		if r.Source != "" {
			w, e := r.media("wiki_list", M{"tree": "clipping", "prefix": r.Source, "limit": 500})
			if e != nil {
				return nil, e
			}
			pages, _ := w["pages"].([]any)
			for _, entry := range pages {
				p, _ := entry.(M)
				if p["slug"] == r.Source && p["status"] != "archived" && p["rev"] != nil {
					proposal["wiki_slug"] = r.Source
					proposal["revision"] = p["rev"]
					proposal["title"] = p["title"]
					break
				}
			}
			if proposal["revision"] == nil {
				return nil, Missing
			}
		}
		if len(r.Values) == 0 {
			return nil, errors.New("select preferences to propose")
		}
		return r.one("INSERT INTO editorial_feedback AS f(author_id,scope,note,proposal,state) VALUES($1,$2,$3,$4,'proposed') RETURNING to_jsonb(f)", r.User, r.Scope, r.Reason, data(proposal))
	}
	if e := r.exec("SELECT pg_advisory_xact_lock(hashtextextended($1,1))", r.Scope+":"+r.Target); e != nil {
		return nil, e
	}
	v, rev, e := r.latest(r.Scope, r.Target)
	if e != nil {
		return nil, e
	}
	if rev != r.Revision {
		return nil, Conflict
	}
	before := object(data(v))
	if r.op == "restore_profile_revision" && r.Restore == 0 {
		v = M{}
	} else if r.op == "restore_profile_revision" {
		var b []byte
		e = r.row("SELECT values_json FROM editorial_profiles WHERE scope=$1 AND target=$2 AND revision=$3", r.Scope, r.Target, r.Restore).Scan(&b)
		if e != nil {
			return nil, e
		}
		v = object(b)
	} else {
		if r.Feedback != "" {
			f, e := r.one("SELECT proposal FROM editorial_feedback WHERE id=$1 AND state='proposed' FOR UPDATE", id(r.Feedback))
			if e != nil {
				return nil, e
			}
			if f["scope"] != r.Scope || f["target"] != r.Target {
				return nil, Conflict
			}
			fields, _ := f["values"].(M)
			merge(v, fields)
			if !r.Preview {
				if e = r.exec("UPDATE editorial_feedback SET state='applied',response_revision=$2 WHERE id=$1", id(r.Feedback), rev+1); e != nil {
					return nil, e
				}
			}
		}
		if r.Preset != "" {
			base, n, e := r.latest("preset", r.Preset)
			if e != nil {
				return nil, e
			}
			if n == 0 {
				return nil, Missing
			}
			merge(v, base)
		}
		merge(v, r.Values)
	}
	if e = preferences(v); e != nil {
		return nil, e
	}
	if r.Preview {
		return M{"before": before, "after": v, "revision": rev}, nil
	}
	return r.one("INSERT INTO editorial_profiles AS p(scope,target,revision,values_json,changed_by,actor,reason) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING to_jsonb(p)", r.Scope, r.Target, rev+1, data(v), r.User, r.Identity, r.Reason)
}
