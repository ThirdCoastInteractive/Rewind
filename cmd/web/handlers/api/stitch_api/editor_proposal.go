package stitch_api

import (
	"context"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"net/http"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func WithPendingEdit(ctx context.Context, dbc *db.DatabaseConnection, viewer pgtype.UUID, row *db.GetStitchReviewStateRow, snap stitch.Snapshot) context.Context {
	p, err := stitch.ReadAlternate(row)
	if err != nil || snap.Revision != p.Revision {
		return ctx
	}
	store := stitch.NewStore(dbc)
	preview, err := store.DryRun(ctx, viewer, row.ID, p.Revision, p.Operations)
	if err != nil {
		return ctx
	}
	title := "another project"
	if _, err := store.ResolveOwner(ctx, viewer, p.Other); err == nil {
		if other, err := dbc.Queries(ctx).GetStitchProject(ctx, p.Other); err == nil && other != nil {
			title = other.Title
		}
	}
	return templates.WithAlternatePreview(ctx, templates.AlternatePreview{Plan: p, Note: row.ReviewNote, OtherTitle: title, Before: stitch.DocumentEndUS(snap.Document), After: preview.Document})
}

func confirmProposal(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		req := c.Request()
		if err := http.NewCrossOriginProtection().Check(req); err != nil {
			return c.String(403, "Open this edit in Stitch to confirm it.")
		}
		viewer, name, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		id, err := editorID(c)
		if err != nil {
			return err
		}
		if editorReadOnly(c, sm, dbc, viewer, id) {
			return c.String(403, "This project is read-only.")
		}
		req.Body = http.MaxBytesReader(c.Response().Writer, req.Body, 4096)
		if err := req.ParseForm(); err != nil || req.PostForm.Get("confirmed") != "yes" || len(req.PostForm.Get("digest")) != 64 {
			return c.String(400, "Confirm the proposed overlap before saving.")
		}
		actor := stitch.Actor{Kind: "user", ID: viewer.String(), Name: name}
		_, err = stitch.NewStore(dbc).ConfirmAlternate(req.Context(), viewer, id, actor, req.PostForm.Get("digest"), "")
		if err != nil {
			return c.String(409, "The alternate cut could not be saved. Reopen Stitch to check the current edit and overlap.")
		}
		return c.Redirect(http.StatusSeeOther, "/stitch/"+id.String())
	}
}
