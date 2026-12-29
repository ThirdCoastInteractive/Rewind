package modeldownloads

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/storage"
)

const reserve = 256 << 20

type transientHubError struct{ error }

var (
	modelID   = regexp.MustCompile(`^gguf:[[:alnum:]][[:alnum:]_.-]{0,127}$`)
	component = regexp.MustCompile(`^[[:alnum:]_][[:alnum:]_.-]{0,190}$`)
	revision  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sha       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	split     = regexp.MustCompile(`(?i)^(.+)-(\d{5})-of-(\d{5})\.gguf$`)
)

func validPath(s string) bool {
	if len(s) > 512 || !filepath.IsLocal(s) {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if !component.MatchString(part) || strings.HasSuffix(part, ".") {
			return false
		}
	}
	return true
}

func (m *manager) plan(ctx context.Context, r Request) (Plan, error) {
	var p Plan
	if !modelID.MatchString(r.Model) {
		return p, errors.New("model name must start with gguf: followed by a local identifier")
	}
	if r.Quant != "" && !component.MatchString(r.Quant) {
		return p, errors.New("invalid quantization")
	}
	if r.Projector != "" && (!validPath(r.Projector) || !strings.HasSuffix(strings.ToLower(r.Projector), ".gguf")) {
		return p, errors.New("projector must be a GGUF filename")
	}
	var files []File
	var err error
	if r.Import != "" {
		if !validPath(r.Import) || r.Repo != "" {
			return p, errors.New("select a relative file or folder in the GGUF import directory")
		}
		files, err = m.importFiles(r.Import)
		p.License = "local"
	} else {
		if strings.Count(r.Repo, "/") != 1 || !validPath(r.Repo) || r.Quant == "" {
			return p, errors.New("provide a Hugging Face organization/repository and quantization")
		}
		if r.Revision == "" {
			r.Revision = "main"
		}
		if !validPath(r.Revision) {
			return p, errors.New("invalid model revision")
		}
		files, err = m.metadata(ctx, r, &p)
	}
	if err != nil {
		return p, err
	}
	p.Files, err = selectFiles(files, r)
	if err != nil {
		return p, err
	}
	if r.Import != "" {
		// A preview runs inside an interactive request. Inspect headers only
		// and give a conservative estimate until the worker pins exact bytes.
		for i, f := range p.Files {
			file, e := m.openImport(f.Name)
			if e != nil {
				return p, e
			}
			if r.Action == "plan" {
				e = checkHeader(file)
				file.Close()
				if e != nil {
					return p, e
				}
				continue
			}
			hash, e := checksum(ctx, file)
			file.Close()
			if e != nil {
				return p, e
			}
			p.Files[i].Hash = hash
		}
		if r.Action != "plan" {
			p.Revision = digest(p.Files)
		}
	}
	unique := map[string]bool{}
	for _, f := range p.Files {
		p.TotalBytes += f.Size
		if f.Hash == "" {
			p.RequiredBytes += f.Size
			continue
		}
		if unique[f.Hash] {
			continue
		}
		unique[f.Hash] = true
		if !regularSize(m.blob(f.Hash), f.Size) {
			left := f.Size
			if st, e := os.Lstat(m.partial(f.Hash)); e == nil && st.Mode().IsRegular() && st.Size() <= left {
				left -= st.Size()
			}
			p.RequiredBytes += left
		}
	}
	p.FreeBytes, err = m.free()
	p.Fits = p.FreeBytes >= p.RequiredBytes+reserve
	return p, err
}

func (m *manager) free() (int64, error) {
	v, e := storage.InspectVolume(m.dir)
	if e != nil {
		return 0, errors.New("could not measure free space on the model drive")
	}
	return int64(v.FreeBytes), nil
}

func digest(files []File) string {
	b, _ := json.Marshal(files)
	d := sha256.Sum256(b)
	return hex.EncodeToString(d[:])
}

// selectFiles rejects ambiguous filenames, incomplete sets, accidental
// draft models, and substitutions of a differently quantized checkpoint.
func selectFiles(files []File, r Request) ([]File, error) {
	var weights, projectors []File
	quant := strings.ToLower(r.Quant)
	for _, f := range files {
		name := strings.ToLower(path.Base(f.Name))
		if !strings.HasSuffix(name, ".gguf") || !validPath(f.Name) {
			continue
		}
		if r.Projector != "" && (strings.EqualFold(f.Name, r.Projector) || strings.EqualFold(name, r.Projector)) {
			f.Projector = true
			projectors = append(projectors, f)
			continue
		}
		if strings.Contains(name, "mmproj") || strings.Contains(name, "dflash") || strings.Contains(strings.ToLower("/"+f.Name), "/mtp/") {
			continue
		}
		base := strings.TrimSuffix(name, ".gguf")
		if parts := split.FindStringSubmatch(name); parts != nil {
			base = parts[1]
		}
		if quant != "" && !strings.HasSuffix(base, "-"+quant) && !strings.HasSuffix(base, "."+quant) && base != quant && !strings.EqualFold(path.Base(path.Dir(f.Name)), quant) {
			continue
		}
		if !strings.HasPrefix(quant, "ud-") && strings.HasSuffix(base, "-ud-"+quant) {
			continue
		}
		weights = append(weights, f)
	}
	if len(weights) == 0 {
		return nil, errors.New("no matching GGUF weights at this revision")
	}
	if r.Projector != "" && len(projectors) != 1 {
		return nil, errors.New("select a single matching vision projector")
	}
	slices.SortFunc(weights, func(a, b File) int { return strings.Compare(a.Name, b.Name) })
	if len(weights) > 1 || split.MatchString(weights[0].Name) {
		for i, f := range weights {
			parts := split.FindStringSubmatch(weights[0].Name)
			if parts == nil || f.Name != fmt.Sprintf("%s-%05d-of-%05d.gguf", parts[1], i+1, len(weights)) {
				return nil, errors.New("incomplete or ambiguous GGUF shard set. Select one quantization and include all shards")
			}
		}
	}
	if r.Engram && len(weights) < 2 {
		return nil, errors.New("split Engram model needs the embedding shard")
	}
	weights = append(weights, projectors...)
	if len(weights) > 256 {
		return nil, errors.New("too many files for a single GGUF model")
	}
	for _, f := range weights {
		if f.Size < 24 || f.Size > 4<<40 || r.Import == "" && !sha.MatchString(f.Hash) {
			return nil, errors.New("weights are missing a valid size or SHA-256 checksum")
		}
	}
	return weights, nil
}

func (m *manager) openImport(name string) (*os.File, error) {
	if !validPath(name) {
		return nil, errors.New("invalid import path")
	}
	f, e := os.OpenInRoot(filepath.Join(m.dir, "import"), filepath.FromSlash(name))
	if e != nil {
		return nil, errors.New("import unavailable. Place your GGUF in the import folder on the models volume")
	}
	if st, e := f.Stat(); e != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("imports must be regular files")
	}
	return f, nil
}
func (m *manager) importFiles(name string) ([]File, error) {
	root, e := os.OpenRoot(filepath.Join(m.dir, "import"))
	if e != nil {
		return nil, errors.New("import folder unavailable")
	}
	defer root.Close()
	st, e := root.Lstat(filepath.FromSlash(name))
	if e != nil {
		return nil, errors.New("could not find that import file or folder")
	}
	if st.Mode().IsRegular() {
		return []File{{Name: name, Size: st.Size()}}, nil
	}
	if !st.IsDir() {
		return nil, errors.New("expected a regular file or directory")
	}
	f, e := root.Open(filepath.FromSlash(name))
	if e != nil {
		return nil, errors.New("could not open import folder")
	}
	defer f.Close()
	entries, e := f.ReadDir(-1)
	if e != nil {
		return nil, errors.New("could not read import folder")
	}
	var out []File
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasSuffix(strings.ToLower(entry.Name()), ".gguf") {
			info, e := entry.Info()
			if e == nil {
				out = append(out, File{Name: path.Join(name, entry.Name()), Size: info.Size()})
			}
		}
	}
	return out, nil
}

func (m *manager) metadata(ctx context.Context, r Request, p *Plan) ([]File, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, e := m.get(ctx, "/api/models/"+r.Repo+"/revision/"+url.PathEscape(r.Revision)+"?blobs=true", 0)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	var info struct {
		SHA      string
		Gated    any
		CardData struct{ License any }
		Siblings []struct {
			RFilename string
			Size      int64
			LFS       *struct {
				SHA256 string
				Size   int64
			}
		}
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&info) != nil || !revision.MatchString(info.SHA) || revision.MatchString(r.Revision) && info.SHA != r.Revision {
		return nil, errors.New("invalid or changed Hugging Face revision")
	}
	p.Repo = r.Repo
	p.Revision = info.SHA
	p.Gated = info.Gated != nil && info.Gated != false
	p.License, _ = info.CardData.License.(string)
	if p.License == "" {
		p.License = "Review the model repository license before installing"
	}
	var files []File
	for _, entry := range info.Siblings {
		f := File{Name: entry.RFilename, Size: entry.Size}
		if entry.LFS != nil {
			f.Hash = entry.LFS.SHA256
			f.Size = entry.LFS.Size
		}
		files = append(files, f)
	}
	return files, nil
}

// Credentials stay on the initial request. Hub file redirects carry signed
// URLs. Never return URLs, headers or Hub response bodies in operation logs.
func newClient() *http.Client {
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = base.Clone()
	}
	tr.ResponseHeaderTimeout = 60 * time.Second
	return &http.Client{Transport: tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		r.Header.Del("Authorization")
		host := strings.ToLower(r.URL.Hostname())
		if len(via) > 6 || r.URL.Scheme != "https" || r.URL.User != nil || r.URL.Port() != "" && r.URL.Port() != "443" || !(host == "huggingface.co" || strings.HasSuffix(host, ".huggingface.co") || strings.HasSuffix(host, ".hf.co")) {
			return errors.New("unexpected model redirect")
		}
		return nil
	}}
}

func (m *manager) get(ctx context.Context, endpoint string, offset int64) (*http.Response, error) {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, m.hub+endpoint, nil)
	if e != nil {
		return nil, errors.New("invalid model request")
	}
	token := strings.TrimSpace(os.Getenv("REWIND_HF_TOKEN"))
	if file := os.Getenv("REWIND_HF_TOKEN_FILE"); file != "" {
		b, e := os.ReadFile(file)
		if e != nil {
			return nil, errors.New("model access token file is unavailable")
		}
		token = strings.TrimSpace(string(b))
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, e := m.client.Do(req)
	if e != nil {
		return nil, transientHubError{errors.New("could not reach model host. Check connectivity and try again")}
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			return nil, errors.New("model access denied. Accept its license on Hugging Face and configure a read token on the ML worker")
		}
		e := fmt.Errorf("model host returned HTTP %d", resp.StatusCode)
		if resp.StatusCode >= 500 || resp.StatusCode == 429 || resp.StatusCode == 408 {
			return nil, transientHubError{e}
		}
		return nil, e
	}
	return resp, nil
}
