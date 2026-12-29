package poster

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"thirdcoast.systems/rewind/internal/db"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// Querier is the subset of a pgx pool used for text styles.
// A show is a creators row (person_shows.show_creator_id). show_text_style
// is read from that row, not from a person.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// LoadProjectStyle reads stitch_projects.text_style for an owner.
func LoadProjectStyle(ctx context.Context, q Querier, projectID, ownerID string) (Style, error) {
	var raw []byte
	err := func() error {
		v, err := sqlcQueries(q).StoreLoadProjectStyleArgs(ctx, projectID, ownerID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&raw, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return Style{}, ErrNotFound
	}
	if err != nil {
		return Style{}, err
	}
	return ParseStyle(raw)
}

// LoadShowStyle reads creators.show_text_style. A missing creator is an empty style.
func LoadShowStyle(ctx context.Context, q Querier, showID string) (Style, error) {
	if showID == "" {
		return Style{}, nil
	}
	var raw []byte
	err := func() error {
		v, err := sqlcQueries(q).StoreLoadShowStyleArgs(ctx, showID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&raw, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return Style{}, nil
	}
	if err != nil {
		return Style{}, err
	}
	return ParseStyle(raw)
}

// LoadPersonStyle reads people.text_style. A missing person is an empty style.
func LoadPersonStyle(ctx context.Context, q Querier, personID string) (Style, error) {
	if personID == "" {
		return Style{}, nil
	}
	var raw []byte
	err := func() error {
		v, err := sqlcQueries(q).StoreLoadPersonStyleArgs(ctx, personID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&raw, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return Style{}, nil
	}
	if err != nil {
		return Style{}, err
	}
	return ParseStyle(raw)
}

// FramePersonStyle is the text style of the only person with a stored face
// near at. Zero or several people yield an empty style. This does not call a model.
func FramePersonStyle(ctx context.Context, q Querier, videoID string, at float64) (Style, error) {
	rows, err := sqlcQueries(q).StoreFramePersonStyleArgs(ctx, videoID, at)
	if err != nil {
		return Style{}, err
	}
	var ids []string
	for _, sqlcRow := range rows {
		var id string
		if err := sqlcAssign(&id, sqlcRow); err != nil {
			return Style{}, err
		}
		ids = append(ids, id)
	}
	if err != nil {
		return Style{}, err
	}
	if len(ids) != 1 {
		return Style{}, nil
	}
	return LoadPersonStyle(ctx, q, ids[0])
}

// VideoFile is the archive path and the show creator for one video.
type VideoFile struct {
	Path   string
	ShowID string
}

// LoadVideoFile reads videos.video_path and videos.show_creator_id.
func LoadVideoFile(ctx context.Context, q Querier, videoID string) (VideoFile, error) {
	var out VideoFile
	err := func() error {
		v, err := sqlcQueries(q).StoreLoadVideoFileArgs(ctx, videoID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&out.Path, v.VideoPath); err != nil {
			return err
		}
		if err = sqlcAssign(&out.ShowID, v.Coalesce); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return VideoFile{}, ErrNotFound
	}
	if err != nil {
		return VideoFile{}, err
	}
	return out, nil
}

// LoadFaceBox reads the nearest stored face box for a person on a video.
// The bool is false when no box is stored. Coordinates are source pixels.
func LoadFaceBox(ctx context.Context, q Querier, videoID, personID string, at float64) (Crop, bool, error) {
	var raw []byte
	var w, h int
	err := func() error {
		v, err := sqlcQueries(q).StoreLoadFaceBoxArgs(ctx, videoID, personID, at)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&raw, v.Box); err != nil {
			return err
		}
		if err = sqlcAssign(&w, v.Width); err != nil {
			return err
		}
		if err = sqlcAssign(&h, v.Height); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return Crop{}, false, nil
	}
	if err != nil {
		return Crop{}, false, err
	}
	c, ok := ParseFaceBox(raw, w, h)
	return c, ok, nil
}

// StoredFace is one face_observations box in source pixels.
// SampleTs is the stored sample this box came from.
type StoredFace struct {
	X, Y, W, H float64
	Score      float64
	FrameW     int
	FrameH     int
	SampleTs   float64
}

// LoadFacesNear reads every face on the nearest succeeded sample within 2.5 seconds.
// No rows means this video has no stored face index near at. It does not call a model.
func LoadFacesNear(ctx context.Context, q Querier, videoID string, at float64) ([]StoredFace, error) {
	rows, err := sqlcQueries(q).StoreLoadFacesNearArgs(ctx, videoID, at)
	if err != nil {
		return nil, err
	}
	out := make([]StoredFace, 0, len(rows))
	for _, row := range rows {
		if row == nil || row.Width <= 0 || row.Height <= 0 {
			continue
		}
		c, ok := ParseFaceBox(row.Box, int(row.Width), int(row.Height))
		if !ok || c.W <= 0 || c.H <= 0 {
			continue
		}
		out = append(out, StoredFace{
			X: float64(c.X), Y: float64(c.Y), W: float64(c.W), H: float64(c.H),
			Score: row.Score, FrameW: int(row.Width), FrameH: int(row.Height), SampleTs: row.SampleTs,
		})
	}
	return out, nil
}

// ReferenceFaces scales stored boxes into the 1920x1080 space the painter uses.
func ReferenceFaces(faces []StoredFace) []Face {
	out := make([]Face, 0, len(faces))
	for _, f := range faces {
		if f.FrameW <= 0 || f.FrameH <= 0 || f.W <= 0 || f.H <= 0 {
			continue
		}
		out = append(out, Face{
			X: f.X * 1920 / float64(f.FrameW),
			Y: f.Y * 1080 / float64(f.FrameH),
			W: f.W * 1920 / float64(f.FrameW),
			H: f.H * 1080 / float64(f.FrameH),
		})
	}
	return out
}

// ParseFaceBox reads {"x1","y1","x2","y2"}. Values at most 1 are fractions of
// the frame. Anything larger is already in source pixels.
func ParseFaceBox(raw []byte, frameW, frameH int) (Crop, bool) {
	if len(raw) == 0 {
		return Crop{}, false
	}
	var b struct {
		X1 float64 `json:"x1"`
		Y1 float64 `json:"y1"`
		X2 float64 `json:"x2"`
		Y2 float64 `json:"y2"`
	}
	if err := json.Unmarshal(raw, &b); err != nil || b.X2 <= b.X1 || b.Y2 <= b.Y1 {
		return Crop{}, false
	}
	if frameW > 0 && frameH > 0 && b.X2 <= 1 && b.Y2 <= 1 {
		b.X1 *= float64(frameW)
		b.X2 *= float64(frameW)
		b.Y1 *= float64(frameH)
		b.Y2 *= float64(frameH)
	}
	return Crop{
		X: int(b.X1),
		Y: int(b.Y1),
		W: int(b.X2 - b.X1),
		H: int(b.Y2 - b.Y1),
	}, true
}

// SetThumbnailPath stores the thumbnail path on the stitch project.
// It does not delete media.
func SetThumbnailPath(ctx context.Context, q Querier, projectID, path, ownerID string) error {
	tag, err := sqlcQueries(q).StoreSetThumbnailPathArgs(ctx, projectID, path, ownerID)
	if err != nil {
		return err
	}
	if tag == 0 {
		return ErrNotFound
	}
	return nil
}
