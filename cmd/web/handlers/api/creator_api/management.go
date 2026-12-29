package creator_api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/creatorlink"
	"thirdcoast.systems/rewind/internal/creators"
	"thirdcoast.systems/rewind/internal/db"
)

type managementSignals struct {
	Tab                          string               `json:"creatorTab"`
	Query                        string               `json:"creatorQuery"`
	Kind                         string               `json:"creatorKind"`
	Sort                         string               `json:"creatorSort"`
	Page                         int                  `json:"creatorPage"`
	SelectedSnapshots            []creators.Selection `json:"selectedSnapshots"`
	TargetCreatorID              string               `json:"targetCreatorID"`
	TargetUpdatedAt              string               `json:"targetUpdatedAt"`
	CreatorName                  string               `json:"creatorName"`
	CreatorNotes                 string               `json:"creatorNotes"`
	RenameCreatorName            string               `json:"renameCreatorName"`
	RowRenameName                string               `json:"rowRenameName"`
	ActionCreatorID              string               `json:"actionCreatorID"`
	ActionCreatorUpdatedAt       string               `json:"actionCreatorUpdatedAt"`
	ActionSnapshots              []creators.Selection `json:"actionSnapshots"`
	PreviewSignature             string               `json:"previewSignature"`
	CandidateKey                 string               `json:"candidateKey"`
	CandidateSnapshots           []creators.Selection `json:"candidateSnapshots"`
	CandidateName                string               `json:"candidateName"`
	CandidateTargetCreatorID     string               `json:"candidateTargetCreatorID"`
	CandidateTargetUpdatedAt     string               `json:"candidateTargetUpdatedAt"`
	CandidateTargetName          string               `json:"candidateTargetName"`
	CreatorReviewRequestSequence int                  `json:"creatorReviewRequestSequence"`
	mergeExactSuggestion         bool
}

// HandleDismissExactSuggestion durably dismisses only the exact reviewed channel set.
func HandleDismissExactSuggestion(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := session(c, sm); err != nil {
			return err
		}
		sig, err := readManagementSignals(c)
		if err != nil {
			return patchFeedback(c, err.Error())
		}
		if err := creatorlink.DismissExact(c.Request().Context(), dbc, sig.CandidateKey, sig.CandidateSnapshots); err != nil {
			return patchFeedback(c, "The suggested match changed or is no longer valid. Refresh the list and review it again.")
		}
		suggestions, err := creatorlink.List(c.Request().Context(), dbc)
		if err != nil {
			return patchFeedback(c, "Suggestion dismissed, but the suggestions could not be refreshed.")
		}
		page, err := creators.New(dbc).List(c.Request().Context(), creators.ListOptions{Query: sig.Query, Kind: sig.Kind, Sort: sig.Sort, Page: sig.Page})
		if err != nil {
			return patchFeedback(c, "Suggestion dismissed, but the management list could not be refreshed.")
		}
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if err := sse.PatchElementTempl(templates.CreatorManagementFeedback("Suggestion dismissed."), datastar.WithSelectorID("creator-management-feedback")); err != nil {
			return err
		}
		if err := sse.PatchSignals([]byte(`{"candidateKey":"","candidateSnapshots":[],"candidateName":"","candidateTargetCreatorID":"","candidateTargetUpdatedAt":"","candidateTargetName":""}`)); err != nil {
			return err
		}
		return sse.PatchElementTempl(templates.CreatorManagementSuggestions(suggestions, page.Groups), datastar.WithSelectorID("creator-management-suggestions"))
	}
}

// HandleMergeExactSuggestion applies one current exact suggestion in a single action.
func HandleMergeExactSuggestion(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := session(c, sm); err != nil {
			return err
		}
		sig, err := readManagementSignals(c)
		if err != nil {
			return patchSuggestionFeedback(c, sig.CandidateKey, "Could not read this suggestion. Refresh and try again.")
		}
		if strings.TrimSpace(sig.CandidateKey) == "" {
			return patchSuggestionFeedback(c, sig.CandidateKey, "This suggestion is no longer valid. Refresh the list and try again.")
		}

		currentSuggestions, err := creatorlink.List(c.Request().Context(), dbc)
		if err != nil {
			return patchSuggestionFeedback(c, sig.CandidateKey, "Could not verify this suggestion. Refresh the list and try again.")
		}
		var candidate *creatorlink.Candidate
		for i := range currentSuggestions {
			if currentSuggestions[i].Key == sig.CandidateKey {
				candidate = &currentSuggestions[i]
				break
			}
		}
		if candidate == nil || !sameCandidateSnapshots(candidate.Channels, sig.CandidateSnapshots) {
			return patchSuggestionFeedback(c, sig.CandidateKey, "This suggested match changed or is no longer valid. Refresh the list and review it again.")
		}

		var groups []creators.Entry
		if candidate.CreatorID != "" {
			page, err := creators.New(dbc).List(c.Request().Context(), creators.ListOptions{Kind: "all", Sort: "name", Page: 1})
			if err != nil {
				return patchSuggestionFeedback(c, sig.CandidateKey, "Could not verify the destination creator. Refresh the list and try again.")
			}
			groups = page.Groups
		}
		input, destination, err := suggestionCombineInput(candidate, sig.CandidateSnapshots, sig.CandidateName, sig.CandidateTargetCreatorID, sig.CandidateTargetUpdatedAt, sig.CandidateTargetName, groups)
		if err != nil {
			return patchSuggestionFeedback(c, sig.CandidateKey, err.Error())
		}

		_, err = creators.New(dbc).Combine(c.Request().Context(), input)
		if err != nil {
			return patchSuggestionFeedback(c, sig.CandidateKey, "This suggested match changed or is no longer valid. Refresh the list and review it again.")
		}
		sig.mergeExactSuggestion = true
		return managementRefresh(c, dbc, sig, "Merged into "+destination+".", false, false)
	}
}

func suggestionCombineInput(candidate *creatorlink.Candidate, expected []creators.Selection, expectedCandidateName, expectedTargetID, expectedTargetUpdatedAt, expectedTargetName string, groups []creators.Entry) (creators.CombineInput, string, error) {
	if candidate == nil || !sameCandidateSnapshots(candidate.Channels, expected) || candidate.Name != expectedCandidateName || candidate.CreatorID != expectedTargetID {
		return creators.CombineInput{}, "", fmt.Errorf("This suggested match changed or is no longer valid. Refresh the list and review it again.")
	}
	input := creators.CombineInput{Channels: expected}
	destination := candidate.Name
	if candidate.CreatorID == "" {
		if expectedTargetUpdatedAt != "" || expectedTargetName != candidate.Name {
			return creators.CombineInput{}, "", fmt.Errorf("This suggested destination changed. Refresh the list and review it again.")
		}
		input.Name = candidate.Name
		return input, destination, nil
	}
	for _, group := range groups {
		if group.Kind == "creator" && group.ID == candidate.CreatorID {
			if group.UpdatedAt != expectedTargetUpdatedAt || group.Name != expectedTargetName {
				return creators.CombineInput{}, "", fmt.Errorf("The suggested destination changed. Refresh the list and review it again.")
			}
			input.CreatorID = group.ID
			input.TargetUpdatedAt = expectedTargetUpdatedAt
			return input, group.Name, nil
		}
	}
	return creators.CombineInput{}, "", fmt.Errorf("The suggested destination creator is no longer active. Refresh the list and review it again.")
}

func sameCandidateSnapshots(channels []creators.Channel, posted []creators.Selection) bool {
	if len(channels) < 2 || len(channels) != len(posted) {
		return false
	}
	byID := make(map[string]creators.Selection, len(posted))
	for _, snapshot := range posted {
		if snapshot.ID == "" {
			return false
		}
		if _, exists := byID[snapshot.ID]; exists {
			return false
		}
		byID[snapshot.ID] = snapshot
	}
	for _, channel := range channels {
		snapshot, exists := byID[channel.ID]
		if !exists || snapshot.CreatorID != channel.CreatorID || snapshot.UpdatedAt != channel.UpdatedAt {
			return false
		}
	}
	return true
}

func patchSuggestionFeedback(c echo.Context, key, message string) error {
	if key == "" {
		return patchFeedback(c, message)
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if err := sse.PatchElementTempl(templates.CreatorSuggestionStatus(key, message), datastar.WithSelectorID(templates.CreatorSuggestionStatusID(key))); err != nil {
		return err
	}
	return sse.PatchSignals([]byte(`{"candidateKey":"","candidateSnapshots":[],"candidateName":"","candidateTargetCreatorID":"","candidateTargetUpdatedAt":"","candidateTargetName":""}`))
}

// HandleManagementIndex returns the current filtered creator management rows.
func HandleManagementIndex(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := session(c, sm); err != nil {
			return err
		}
		sig, err := readManagementSignals(c)
		if err != nil {
			return patchDirectoryLoadError(c, err.Error())
		}
		page, err := creators.New(dbc).List(c.Request().Context(), creators.ListOptions{Query: sig.Query, Kind: sig.Kind, Sort: sig.Sort, Page: sig.Page})
		if err != nil {
			return patchDirectoryLoadError(c, "Could not load the creator list. Try again.")
		}
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if err := sse.PatchElementTempl(templates.CreatorManagementList(page.Entries, sig.SelectedSnapshots), datastar.WithSelectorID("creator-management-list")); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.CreatorManagementGroups(page.Groups, sig.TargetCreatorID), datastar.WithSelectorID("creator-management-groups")); err != nil {
			return err
		}
		count := -1
		if suggestions, err := creatorlink.ListFromChannels(c.Request().Context(), dbc, page.Channels); err == nil {
			count = len(suggestions)
			if sig.Tab == "suggestions" {
				if err := sse.PatchElementTempl(templates.CreatorManagementSuggestions(suggestions, page.Groups), datastar.WithSelectorID("creator-management-suggestions")); err != nil {
					return err
				}
			}
		} else {
			if err := sse.PatchSignals([]byte(`{"creatorSuggestionFailed":true}`)); err != nil {
				return err
			}
		}
		patch := map[string]any{"creatorPage": page.Page, "creatorPages": page.Pages, "creatorTotal": page.Total, "creatorLoaded": true, "creatorLoadFailed": false}
		if count >= 0 {
			patch["creatorSuggestionCount"] = count
			patch["creatorSuggestionFailed"] = false
		}
		encoded, _ := json.Marshal(patch)
		if err := sse.PatchSignals(encoded); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.CreatorManagementFeedback(""), datastar.WithSelectorID("creator-management-feedback")); err != nil {
			return err
		}
		state, _ := json.Marshal(map[string]any{"q": sig.Query, "kind": sig.Kind, "sort": sig.Sort, "page": sig.Page})
		return sse.ExecuteScript(fmt.Sprintf("window.RewindCreatorDirectory?.applied(%s, %d)", state, page.Page))
	}
}

func patchDirectoryLoadError(c echo.Context, message string) error {
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if err := sse.PatchElementTempl(templates.CreatorManagementFeedback(message), datastar.WithSelectorID("creator-management-feedback")); err != nil {
		return err
	}
	return sse.PatchSignals([]byte(`{"creatorLoadFailed":true}`))
}

// HandleManagementPreview previews the exact channel membership produced by a grouping action.
func HandleManagementPreview(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := session(c, sm); err != nil {
			return err
		}
		sig, err := readManagementSignals(c)
		if err != nil {
			return patchFeedback(c, err.Error())
		}
		if len(sig.SelectedSnapshots) == 0 {
			return patchPreviewFeedback(c, "Select at least one channel or creator first.", sig.CreatorReviewRequestSequence)
		}
		input := combineInput(sig)
		preview, err := creators.New(dbc).Preview(c.Request().Context(), input)
		if err != nil {
			return patchPreviewFeedback(c, managementError(err), sig.CreatorReviewRequestSequence)
		}
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if err := sse.PatchElementTempl(templates.CreatorManagementPreview(preview), datastar.WithSelectorID("creator-management-preview")); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.CreatorManagementFeedback("Review the resulting channel membership, then save."), datastar.WithSelectorID("creator-management-feedback")); err != nil {
			return err
		}
		return sse.PatchSignals([]byte(fmt.Sprintf(`{"previewValid":true,"previewSignature":%q,"creatorReviewPreviewSequence":%d}`, combineSignature(input), sig.CreatorReviewRequestSequence)))
	}
}

func patchPreviewFeedback(c echo.Context, message string, requestSequence int) error {
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if err := sse.PatchElementTempl(templates.CreatorManagementFeedback(message), datastar.WithSelectorID("creator-management-feedback")); err != nil {
		return err
	}
	return sse.PatchSignals([]byte(fmt.Sprintf(`{"previewValid":false,"previewSignature":"","creatorReviewPreviewSequence":%d}`, requestSequence)))
}

// HandleManagementCombine applies a reviewed grouping action.
func HandleManagementCombine(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := session(c, sm); err != nil {
			return err
		}
		sig, err := readManagementSignals(c)
		if err != nil {
			return patchFeedback(c, err.Error())
		}
		if len(sig.SelectedSnapshots) == 0 {
			return patchFeedback(c, "Select at least one channel or creator first.")
		}
		input := combineInput(sig)
		if sig.PreviewSignature == "" || sig.PreviewSignature != combineSignature(input) {
			return patchFeedback(c, "The reviewed grouping changed. Preview it again before saving.")
		}
		_, err = creators.New(dbc).Combine(c.Request().Context(), input)
		if err != nil {
			return patchFeedback(c, managementError(err))
		}
		return managementRefresh(c, dbc, sig, "Grouping saved.", true, true)
	}
}

// HandleManagementRename renames the one selected creator using its current snapshot.
func HandleManagementRename(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := session(c, sm); err != nil {
			return err
		}
		sig, err := readManagementSignals(c)
		if err != nil {
			return patchFeedback(c, err.Error())
		}
		if strings.TrimSpace(sig.ActionCreatorID) == "" || strings.TrimSpace(sig.ActionCreatorUpdatedAt) == "" {
			return patchFeedback(c, "Choose a creator row to rename.")
		}
		if err := creators.New(dbc).Rename(c.Request().Context(), sig.ActionCreatorID, strings.TrimSpace(sig.RowRenameName), sig.ActionCreatorUpdatedAt); err != nil {
			return patchEntryFeedback(c, sig.ActionCreatorID, managementError(err))
		}
		return managementRefresh(c, dbc, sig, "Creator renamed.", false, false)
	}
}

// HandleManagementSeparate unlinks selected channels after checking their snapshots.
func HandleManagementSeparate(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := session(c, sm); err != nil {
			return err
		}
		sig, err := readManagementSignals(c)
		if err != nil {
			return patchFeedback(c, err.Error())
		}
		selections := sig.ActionSnapshots
		clearSelection := false
		if len(selections) == 0 {
			selections = sig.SelectedSnapshots
			clearSelection = true
		}
		if len(selections) == 0 {
			return patchFeedback(c, "Select at least one channel first.")
		}
		if err := creators.New(dbc).Separate(c.Request().Context(), selections); err != nil {
			if sig.ActionCreatorID != "" {
				return patchEntryFeedback(c, sig.ActionCreatorID, managementError(err))
			}
			return patchFeedback(c, managementError(err))
		}
		return managementRefresh(c, dbc, sig, "Selected channels separated.", clearSelection, false)
	}
}

// HandleManagementDissolve removes a creator identity after checking every member snapshot.
func HandleManagementDissolve(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := session(c, sm); err != nil {
			return err
		}
		sig, err := readManagementSignals(c)
		if err != nil {
			return patchFeedback(c, err.Error())
		}
		id, selections := sig.ActionCreatorID, sig.ActionSnapshots
		clearSelection := false
		if id == "" {
			var err error
			id, _, err = oneCreatorSnapshot(sig.SelectedSnapshots)
			if err != nil {
				return patchFeedback(c, err.Error())
			}
			selections = sig.SelectedSnapshots
			clearSelection = true
		}
		if len(selections) == 0 {
			return patchEntryFeedback(c, id, "The creator row did not include channel snapshots. Refresh and review it again.")
		}
		if err := creators.New(dbc).Dissolve(c.Request().Context(), id, selections); err != nil {
			return patchEntryFeedback(c, id, managementError(err))
		}
		return managementRefresh(c, dbc, sig, "Creator dissolved; channels are standalone.", clearSelection, false)
	}
}

func session(c echo.Context, sm *auth.SessionManager) (string, string, error) {
	userID, username, err := sm.GetSession(c.Request())
	if err != nil {
		return "", "", echo.NewHTTPError(401, "unauthorized")
	}
	return userID, username, nil
}

func readManagementSignals(c echo.Context) (managementSignals, error) {
	var sig managementSignals
	if err := datastar.ReadSignals(c.Request(), &sig); err != nil {
		return sig, fmt.Errorf("Could not read the submitted creator selection. Refresh and try again.")
	}
	return sig, nil
}

func oneCreatorSnapshot(selections []creators.Selection) (string, string, error) {
	creatorID := ""
	for _, selection := range selections {
		if selection.CreatorID == "" {
			return "", "", fmt.Errorf("Select a grouped creator row first.")
		}
		if creatorID == "" {
			creatorID = selection.CreatorID
			continue
		}
		if selection.CreatorID != creatorID {
			return "", "", fmt.Errorf("Select members of one creator only; refresh the list and review the selection.")
		}
	}
	return creatorID, "", nil
}

func managementError(err error) string {
	if err == nil {
		return ""
	}
	return "This selection is out of date or invalid. Refresh the list and review it again. " + err.Error()
}

func managementRefresh(c echo.Context, dbc *db.DatabaseConnection, sig managementSignals, message string, clearSelection, triggerInPreview bool) error {
	page, err := creators.New(dbc).List(c.Request().Context(), creators.ListOptions{Query: sig.Query, Kind: sig.Kind, Sort: sig.Sort, Page: sig.Page})
	if err != nil {
		slog.Error("reload creator management list", "error", err)
		return patchFeedback(c, "Saved, but the list could not be refreshed.")
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	selected := sig.SelectedSnapshots
	if clearSelection {
		selected = nil
	}
	if sig.mergeExactSuggestion && len(sig.CandidateSnapshots) > 0 {
		selected = withoutSelection(selected, sig.CandidateSnapshots)
	}
	if !clearSelection && len(sig.ActionSnapshots) > 0 {
		selected = withoutSelection(selected, sig.ActionSnapshots)
	}
	targetID := activeTargetID(page.Groups, sig.TargetCreatorID)
	if err := sse.PatchElementTempl(templates.CreatorManagementGroups(page.Groups, targetID), datastar.WithSelectorID("creator-management-groups")); err != nil {
		return err
	}
	suggestions, suggestionErr := creatorlink.ListFromChannels(c.Request().Context(), dbc, page.Channels)
	if suggestionErr == nil && !sig.mergeExactSuggestion {
		if err := sse.PatchElementTempl(templates.CreatorManagementSuggestions(suggestions, page.Groups), datastar.WithSelectorID("creator-management-suggestions")); err != nil {
			return err
		}
	}
	if err := sse.PatchElementTempl(templates.CreatorManagementFeedback(message), datastar.WithSelectorID("creator-management-feedback")); err != nil {
		return err
	}
	targetUpdatedAt := groupUpdatedAt(page.Groups, targetID)
	if selected == nil {
		selected = []creators.Selection{}
	}
	patch := map[string]any{"creatorPage": page.Page, "creatorPages": page.Pages, "creatorTotal": page.Total, "targetCreatorID": targetID, "targetUpdatedAt": targetUpdatedAt, "previewValid": false, "previewSignature": "", "actionSnapshots": []creators.Selection{}, "actionCreatorID": "", "actionCreatorUpdatedAt": ""}
	if clearSelection || len(sig.ActionSnapshots) > 0 || sig.mergeExactSuggestion {
		patch["selectedSnapshots"] = selected
		patch["selectedCount"] = len(selected)
	}
	if sig.mergeExactSuggestion {
		patch["candidateKey"] = ""
		patch["candidateSnapshots"] = []creators.Selection{}
		patch["candidateName"] = ""
		patch["candidateTargetCreatorID"] = ""
		patch["candidateTargetUpdatedAt"] = ""
		patch["candidateTargetName"] = ""
	}
	data, _ := json.Marshal(patch)
	if err := sse.PatchSignals(data); err != nil {
		return err
	}
	// Patch the initiating control last: removing a clicked row button or preview
	// save button can cancel the browser's in-flight Datastar request.
	if triggerInPreview {
		if err := sse.PatchElementTempl(templates.CreatorManagementList(page.Entries, selected), datastar.WithSelectorID("creator-management-list")); err != nil {
			return err
		}
		return sse.PatchElementTempl(templates.CreatorManagementPreviewEmpty(), datastar.WithSelectorID("creator-management-preview"))
	}
	if err := sse.PatchElementTempl(templates.CreatorManagementPreviewEmpty(), datastar.WithSelectorID("creator-management-preview")); err != nil {
		return err
	}
	if err := sse.PatchElementTempl(templates.CreatorManagementList(page.Entries, selected), datastar.WithSelectorID("creator-management-list")); err != nil {
		return err
	}
	if sig.mergeExactSuggestion {
		if suggestionErr != nil {
			return sse.PatchElementTempl(templates.CreatorManagementSuggestionsWithFeedback(nil, page.Groups, message+" Suggestions could not be refreshed."), datastar.WithSelectorID("creator-management-suggestions"))
		}
		return sse.PatchElementTempl(templates.CreatorManagementSuggestionsWithFeedback(suggestions, page.Groups, message), datastar.WithSelectorID("creator-management-suggestions"))
	}
	return nil
}

func withoutSelection(selected, removed []creators.Selection) []creators.Selection {
	remove := make(map[string]struct{}, len(removed))
	for _, item := range removed {
		remove[item.ID] = struct{}{}
	}
	out := make([]creators.Selection, 0, len(selected))
	for _, item := range selected {
		if _, ok := remove[item.ID]; !ok {
			out = append(out, item)
		}
	}
	return out
}

func groupUpdatedAt(groups []creators.Entry, id string) string {
	for _, group := range groups {
		if group.ID == id {
			return group.UpdatedAt
		}
	}
	return ""
}

func activeTargetID(groups []creators.Entry, id string) string {
	if id == "" {
		return ""
	}
	for _, group := range groups {
		if group.Kind == "creator" && group.ID == id {
			return id
		}
	}
	return ""
}

func patchFeedback(c echo.Context, message string) error {
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	return sse.PatchElementTempl(templates.CreatorManagementFeedback(message), datastar.WithSelectorID("creator-management-feedback"))
}

func patchEntryFeedback(c echo.Context, id, message string) error {
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if err := sse.PatchElementTempl(templates.CreatorManagementRowFeedback(id, message), datastar.WithSelectorID("creator-row-status-"+id)); err != nil {
		return err
	}
	return sse.PatchElementTempl(templates.CreatorManagementFeedback(message), datastar.WithSelectorID("creator-management-feedback"))
}

func combineInput(sig managementSignals) creators.CombineInput {
	return creators.CombineInput{Channels: sig.SelectedSnapshots, CreatorID: sig.TargetCreatorID, Name: strings.TrimSpace(sig.CreatorName), Notes: strings.TrimSpace(sig.CreatorNotes), TargetUpdatedAt: sig.TargetUpdatedAt}
}

func combineSignature(input creators.CombineInput) string {
	data, _ := json.Marshal(input)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
