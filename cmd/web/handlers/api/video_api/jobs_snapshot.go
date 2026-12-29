package video_api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

type videoJobSnapshot struct {
	VideoID   string
	MLJobs    []*db.MlJob
	Health    []*db.MlRuntimeHealth
	Generated templates.GeneratedAssets
	Downloads []*db.DownloadJob
	Ingests   map[string][]*db.IngestJob
	Media     templates.VideoDetail
}

func processingSnapshotVersion(ctx context.Context, snapshot videoJobSnapshot) (string, error) {
	jobs := make([]*db.MlJob, 0, len(snapshot.MLJobs))
	for _, job := range snapshot.MLJobs {
		if job == nil {
			continue
		}
		copy := *job
		// These timestamps only appear in collapsed history. A live heartbeat
		// is not a status/progress change and must not repaint the controls.
		copy.LockedAt = pgtype.Timestamptz{}
		copy.UpdatedAt = pgtype.Timestamptz{}
		jobs = append(jobs, &copy)
	}
	type runtimeIssue struct{ Kind, LastError string }
	health := make([]runtimeIssue, 0, len(snapshot.Health))
	for _, row := range snapshot.Health {
		if row != nil {
			health = append(health, runtimeIssue{row.Kind, row.LastError})
		}
	}
	raw, err := json.Marshal(struct {
		ID     string
		Access any
		Jobs   []*db.MlJob
		Health []runtimeIssue
		Assets templates.GeneratedAssets
	}{snapshot.VideoID, ctx.Value(ctxkeys.AccessLevel), jobs, health, snapshot.Generated})
	if err != nil {
		return "", err
	}
	return videoFragmentVersion(raw), nil
}

func videoFragmentVersion(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func renderVideoFragment(ctx context.Context, component templ.Component) (string, error) {
	var buf bytes.Buffer
	err := component.Render(ctx, &buf)
	return buf.String(), err
}

func patchVideoJobSnapshot(c echo.Context, snapshot videoJobSnapshot) error {
	_, err := writeVideoJobSnapshot(c, nil, snapshot, c.QueryParam("version"), c.Request().Method == http.MethodGet)
	return err
}

// writeVideoJobSnapshot patches only the sections whose version changed.
// A nil sse starts a one-shot stream. notModified with a matching version
// returns 204 for that one-shot and writes nothing on an already-open stream.
func writeVideoJobSnapshot(c echo.Context, sse *datastar.ServerSentEventGenerator, snapshot videoJobSnapshot, previousVersion string, notModified bool) (string, error) {
	ctx := c.Request().Context()
	processingVersion, err := processingSnapshotVersion(ctx, snapshot)
	if err != nil {
		return "", err
	}
	history, err := renderVideoFragment(ctx, templates.VideoJobsList(snapshot.Downloads, snapshot.Ingests))
	if err != nil {
		return "", err
	}
	media, err := renderVideoFragment(ctx, templates.VideoAssetControls(snapshot.Media))
	if err != nil {
		return "", err
	}
	versions := []string{processingVersion, videoFragmentVersion([]byte(history)), videoFragmentVersion([]byte(media))}
	version := strings.Join(versions, ".")
	if notModified && previousVersion == version {
		if sse == nil {
			return version, c.NoContent(http.StatusNoContent)
		}
		return version, nil
	}
	previous := strings.Split(previousVersion, ".")
	if len(previous) != len(versions) {
		previous = make([]string, len(versions))
	}
	if sse == nil {
		sse = datastar.NewSSE(c.Response().Writer, c.Request())
	}
	if previous[0] != versions[0] {
		if err = sse.PatchElementTempl(templates.VideoProcessing(snapshot.VideoID, snapshot.MLJobs, snapshot.Health, snapshot.Generated)); err != nil {
			return "", err
		}
	}
	if previous[1] != versions[1] {
		if err = sse.PatchElements(history, datastar.WithSelectorID("video-jobs-list"), datastar.WithModeInner()); err != nil {
			return "", err
		}
	}
	if previous[2] != versions[2] {
		if err = sse.PatchElements(media, datastar.WithSelectorID("video-asset-controls")); err != nil {
			return "", err
		}
	}
	signals, _ := json.Marshal(map[string]string{"videoJobsVersion": version})
	if err = sse.PatchSignals(signals); err != nil {
		return "", err
	}
	return version, nil
}
