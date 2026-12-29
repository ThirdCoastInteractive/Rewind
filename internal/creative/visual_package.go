package creative

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

func init() {
	register("visual_package", "Download a ZIP with request.json and up to 16 approved reference JPEGs, including start and end frames, for a reserved external generation. Pass id and expected_revision. No submission or charge.", false, visualPackage)
}

func visualPackage(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	if int64(vnum(a, "expected_revision")) != p.Revision {
		return Result{}, ErrConflict
	}
	job := p.Items[vstr(a, "id")]
	provider, state := vstr(job.Data, "provider"), vstr(job.Data, "state")
	if job.Kind != "generation" || !vapproved(job) || (provider != "image" && provider != "video") || (state != "uncertain" && state != "submitted") {
		return Result{}, errors.New("select a reserved external generation")
	}
	// Only include provider inputs. Do not export account details, receipts,
	// project notes, local filenames or unrelated metadata.
	manifest := map[string]any{}
	for _, k := range []string{"provider", "model", "prompt", "negative_prompt", "seed", "width", "height", "duration_us"} {
		if v, ok := job.Data[k]; ok {
			manifest[k] = v
		}
	}
	var ids []string
	for _, id := range vlist[string](job.Data["reference_ids"]) {
		ids = vadd(ids, id)
	}
	for _, key := range []string{"start_frame_id", "end_frame_id"} {
		ids = vadd(ids, vstr(job.Data, key))
	}
	if len(ids) > 16 {
		return Result{}, errors.New("choose at most 16 different images for a ZIP")
	}
	files := map[string]string{}
	refs := []string{}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	add := func(name string, data []byte) error {
		if out.Len()+len(data) > 12<<20 {
			return errors.New("reference bundle exceeds 12 MiB")
		}
		f, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return err
	}
	for j, id := range ids {
		if !vapproved(p.Items[id]) {
			return Result{}, errors.New("a reference needs approval again")
		}
		data, err := visualImage(ctx, s, p, id)
		if err != nil {
			return Result{}, err
		}
		name := fmt.Sprintf("reference-%02d.jpg", j+1)
		if err = add(name, data); err != nil {
			return Result{}, err
		}
		files[id] = name
		refs = append(refs, name)
	}
	manifest["references"] = refs
	for _, key := range []string{"start_frame", "end_frame"} {
		if name := files[vstr(job.Data, key+"_id")]; name != "" {
			manifest[key] = name
		}
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return Result{}, err
	}
	if err = add("request.json", raw); err != nil {
		return Result{}, err
	}
	if err = z.Close(); err != nil {
		return Result{}, err
	}
	if out.Len() > 12<<20 {
		return Result{}, errors.New("reference bundle exceeds 12 MiB")
	}
	return Result{Value: manifest, MIME: "application/zip", Media: out.Bytes()}, nil
}
