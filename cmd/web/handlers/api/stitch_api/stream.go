package stitch_api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	rewindmcp "thirdcoast.systems/rewind/internal/mcp"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/utils/filename"
)

var pngFileMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

type stitchStreamGrant struct {
	user      pgtype.UUID
	signed    bool
	assetKind string
	bearer    bool
}

// HandleStitchStream serves a completed stitch export as an inline stream
// with HEAD and Range support. Signed capabilities expire within one hour;
// session and bearer requests require project access and authorized sources.
func HandleStitchStream(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return handleStitchMedia(sm, dbc, false)
}

func handleStitchMedia(sm *auth.SessionManager, dbc *db.DatabaseConnection, attachment bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		jobUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		grant, ok := stitchStreamGrantFrom(c, sm, dbc, jobUUID.String(), time.Now())
		if !ok {
			return c.String(401, "unauthorized")
		}
		if grant.signed && grant.assetKind == "frame" {
			if png, ok := stitch.GetCaptionFramePreview(jobUUID.String()); ok {
				c.Response().Header().Set("Cache-Control", "private, max-age=3600, immutable")
				return c.Blob(http.StatusOK, "image/png", png)
			}
			if wav, ok := stitch.GetAudioPreview(jobUUID.String()); ok {
				c.Response().Header().Set("Cache-Control", "private, max-age=3600, immutable")
				return c.Blob(http.StatusOK, "audio/wav", wav)
			}
			if sample, format, ok := stitch.ReadPreviewFile(jobUUID.String()); ok {
				c.Response().Header().Set("Cache-Control", "private, no-store")
				return c.Blob(http.StatusOK, format, sample)
			}
		}
		if dbc == nil {
			return c.String(500, "failed to load stitch job")
		}

		ctx := c.Request().Context()
		q := dbc.Queries(ctx)

		job, err := q.GetStitchJob(ctx, jobUUID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return c.String(404, "stitch job not found")
			}
			return c.String(500, "failed to load stitch job")
		}
		still := false
		if grant.signed {
			kind, err := stitchRenderKind(ctx, dbc, jobUUID)
			if err != nil {
				return c.String(404, "stitch job not found")
			}
			if kind != grant.assetKind || !stitchSignedAsset(kind, job.FilePath) {
				return c.String(401, "unauthorized")
			}
			still = kind == "frame"
		} else {
			if err := requireStitchJobAccess(c, sm, q, job, grant.user); err != nil {
				return err
			}
			if err := requireStitchRenderJobSources(c, dbc, job); err != nil {
				return err
			}
			kind, err := stitchRenderKind(ctx, dbc, jobUUID)
			if err != nil {
				return c.String(404, "stitch job not found")
			}
			still = kind == "frame"
		}
		if job.Status != db.ExportStatusReady {
			return c.String(409, "stitch export not ready")
		}

		f, err := os.Open(job.FilePath)
		if err != nil {
			return c.String(410, "export file missing")
		}
		defer f.Close()
		if still && !hasPNGMagic(f) {
			return c.String(401, "unauthorized")
		}

		st, err := f.Stat()
		if err != nil {
			return c.String(500, "failed to stat export file")
		}

		ext := filepath.Ext(job.FilePath)
		if ct := mime.TypeByExtension(ext); ct != "" {
			c.Response().Header().Set(echo.HeaderContentType, ct)
		}
		if attachment {
			title := filename.Sanitize(job.Title, 80)
			if title == "" {
				title = "stitch"
			}
			c.Response().Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": title + "-" + jobUUID.String() + ext}))
			_ = q.UpdateStitchJobLastAccessed(ctx, jobUUID)
		}
		c.Response().Header().Set("Accept-Ranges", "bytes")

		http.ServeContent(c.Response(), c.Request(), job.FilePath, st.ModTime(), f)
		return nil
	}
}

// stitchStreamGrantFrom accepts a path/kind-scoped signed URL, then a
// session, then the same bearer token MCP uses. Anonymous requests fail.
func stitchStreamGrantFrom(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection, jobID string, now time.Time) (stitchStreamGrant, bool) {
	if c.Request() != nil {
		kind := strings.TrimSpace(c.QueryParam("kind"))
		if strings.HasSuffix(c.Request().URL.Path, "/download") {
			if rewindmcp.ValidStitchDownloadSignature(jobID, kind, c.QueryParam("exp"), c.QueryParam("sig"), now) {
				return stitchStreamGrant{signed: true, assetKind: kind}, true
			}
		} else {
			if (kind == "preview" || kind == "export") && rewindmcp.ValidStitchAssetSignature(jobID, kind, c.QueryParam("exp"), c.QueryParam("sig"), now) {
				return stitchStreamGrant{signed: true, assetKind: kind}, true
			}
			// Existing frame URLs omit the kind query parameter. Keep accepting
			// those signatures as frame-only capabilities for their original TTL.
			if (kind == "" || kind == "frame") && rewindmcp.ValidStitchFrameSignature(jobID, c.QueryParam("exp"), c.QueryParam("sig"), now) {
				return stitchStreamGrant{signed: true, assetKind: "frame"}, true
			}
		}
	}
	if sm != nil {
		if user, _, err := common.RequireSessionUser(c, sm); err == nil {
			return stitchStreamGrant{user: user}, true
		}
	}
	header := ""
	if c.Request() != nil {
		header = strings.TrimSpace(c.Request().Header.Get("Authorization"))
	}
	if header != "" && dbc != nil {
		tok, err := rewindmcp.Authenticate(c.Request().Context(), dbc, header)
		if err == nil && tok != nil && tok.UserID.Valid {
			return stitchStreamGrant{user: tok.UserID, bearer: true}, true
		}
	}
	return stitchStreamGrant{}, false
}

func stitchRenderKind(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) (string, error) {
	var kind string
	err := func() error {
		v, err := sqlcQueries(dbc).StreamStitchRenderKindArgs(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&kind, v); err != nil {
			return err
		}
		return nil
	}()
	return kind, err
}

func stitchFrameStill(kind, path string) bool {
	return kind == "frame" && strings.EqualFold(filepath.Ext(strings.TrimSpace(path)), ".png")
}

func stitchSignedAsset(kind, path string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	if kind == "frame" {
		return ext == ".png"
	}
	return (kind == "preview" || kind == "export") && (ext == ".mp4" || ext == ".webm")
}

func hasPNGMagic(f io.ReadSeeker) bool {
	var hdr [8]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return false
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false
	}
	return bytes.Equal(hdr[:], pngFileMagic)
}
