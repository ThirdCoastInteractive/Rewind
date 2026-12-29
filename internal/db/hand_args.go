// Hand-written adapters that coerce call-site values into sqlc parameters.
// make sqlc does not generate this file.

package db

import (
	"context"
	"reflect"

	"github.com/jackc/pgx/v5/pgtype"
)

func (q *Queries) ActivityActivityMiddlewareArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (out int64, err error) {
	var params ActivityActivityMiddlewareParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return out, err
	}
	return q.ActivityActivityMiddleware(ctx, &params)
}

func (q *Queries) AgentStatusSetAgentStatusArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (out []byte, err error) {
	var params AgentStatusSetAgentStatusParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return out, err
	}
	return q.AgentStatusSetAgentStatus(ctx, &params)
}

func (q *Queries) AgentsLoadAgentActivityArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out []*AgentsLoadAgentActivityRow, err error) {
	var params AgentsLoadAgentActivityParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.AgentsLoadAgentActivity(ctx, &params)
}

func (q *Queries) AgentsLoadAgentActivity2Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any) (out []*AgentsLoadAgentActivity2Row, err error) {
	var params AgentsLoadAgentActivity2Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6}); err != nil {
		return out, err
	}
	return q.AgentsLoadAgentActivity2(ctx, &params)
}

func (q *Queries) AgentsLoadBuiltinAgentSessionsArgs(ctx context.Context, arg0 any, arg1 any) (out []*AgentsLoadBuiltinAgentSessionsRow, err error) {
	var params AgentsLoadBuiltinAgentSessionsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.AgentsLoadBuiltinAgentSessions(ctx, &params)
}

func (q *Queries) AliasLoadAliasesArgs(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.AliasLoadAliases(ctx, param)
}

func (q *Queries) AliasMutateAliasArgs(ctx context.Context, arg0 any) (out *AliasMutateAliasRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.AliasMutateAlias(ctx, param)
}

func (q *Queries) AliasPersistAliasesArgs(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.AliasPersistAliases(ctx, param)
}

func (q *Queries) AliasReplaceAliasesArgs(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.AliasReplaceAliases(ctx, param)
}

func (q *Queries) AliasReplaceAliases2Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params AliasReplaceAliases2Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.AliasReplaceAliases2(ctx, &params)
}

func (q *Queries) AliasReplaceAliases3Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.AliasReplaceAliases3(ctx, param)
}

func (q *Queries) AlignmentApplyApplyAlignmentResultOnceArgs(ctx context.Context, arg0 any, arg1 any) (out *AlignmentApplyApplyAlignmentResultOnceRow, err error) {
	var params AlignmentApplyApplyAlignmentResultOnceParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.AlignmentApplyApplyAlignmentResultOnce(ctx, &params)
}

func (q *Queries) AlignmentApplyApplyAlignmentResultOnce2Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params AlignmentApplyApplyAlignmentResultOnce2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.AlignmentApplyApplyAlignmentResultOnce2(ctx, &params)
}

func (q *Queries) AlignmentApplyApplyAlignmentResultOnce3Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params AlignmentApplyApplyAlignmentResultOnce3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.AlignmentApplyApplyAlignmentResultOnce3(ctx, &params)
}

func (q *Queries) AlignmentApplyApplyAlignmentResultOnce4Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params AlignmentApplyApplyAlignmentResultOnce4Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.AlignmentApplyApplyAlignmentResultOnce4(ctx, &params)
}

func (q *Queries) AlignmentApplyApplyAlignmentResultOnce5Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params AlignmentApplyApplyAlignmentResultOnce5Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.AlignmentApplyApplyAlignmentResultOnce5(ctx, &params)
}

func (q *Queries) AlignmentApplyApplyAlignmentResultOnce6Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.AlignmentApplyApplyAlignmentResultOnce6(ctx, param)
}

func (q *Queries) AlignmentGroupCompleteCaptionAlignmentGroupArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params AlignmentGroupCompleteCaptionAlignmentGroupParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.AlignmentGroupCompleteCaptionAlignmentGroup(ctx, &params)
}

func (q *Queries) AlignmentGroupFailCaptionAlignmentGroupArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (err error) {
	var params AlignmentGroupFailCaptionAlignmentGroupParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return err
	}
	return q.AlignmentGroupFailCaptionAlignmentGroup(ctx, &params)
}

func (q *Queries) AlignmentWorkerClaimAlignmentArgs(ctx context.Context, arg0 any) (out *AlignmentWorkerClaimAlignmentRow, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.AlignmentWorkerClaimAlignment(ctx, param)
}

func (q *Queries) AlignmentWorkerFinishAlignmentJobArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params AlignmentWorkerFinishAlignmentJobParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.AlignmentWorkerFinishAlignmentJob(ctx, &params)
}

func (q *Queries) AnalyzerChannelMembershipArgs(ctx context.Context, arg0 any) (out *AnalyzerChannelMembershipRow, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.AnalyzerChannelMembership(ctx, param)
}

func (q *Queries) AnalyzerEnsureArgs(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.AnalyzerEnsure(ctx, param)
}

func (q *Queries) AnalyzerKeepArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (err error) {
	var params AnalyzerKeepParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return err
	}
	return q.AnalyzerKeep(ctx, &params)
}

func (q *Queries) AnalyzerRecountArgs(ctx context.Context, arg0 any) (err error) {
	var param []pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.AnalyzerRecount(ctx, param)
}

func (q *Queries) AnalyzerSelectArgs(ctx context.Context, arg0 any) (out *AnalyzerSelectRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.AnalyzerSelect(ctx, param)
}

func (q *Queries) AnalyzerWeeksArgs(ctx context.Context, arg0 any) (out []*AnalyzerWeeksRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.AnalyzerWeeks(ctx, param)
}

func (q *Queries) ApplyCreateStubPageArgs(ctx context.Context, arg0 any, arg1 any) (out bool, err error) {
	var params ApplyCreateStubPageParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ApplyCreateStubPage(ctx, &params)
}

func (q *Queries) AttachProjectParentArgs(ctx context.Context, arg0 any) (out *AttachProjectParentRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.AttachProjectParent(ctx, param)
}

func (q *Queries) AudioAnalysisLoadSpeakerIdentityPersonIDsArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out []*AudioAnalysisLoadSpeakerIdentityPersonIDsRow, err error) {
	var params AudioAnalysisLoadSpeakerIdentityPersonIDsParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.AudioAnalysisLoadSpeakerIdentityPersonIDs(ctx, &params)
}

func (q *Queries) AudioAnalysisLoadSpeakerVoiceProfileArgs(ctx context.Context, arg0 any, arg1 any) (out *AudioAnalysisLoadSpeakerVoiceProfileRow, err error) {
	var params AudioAnalysisLoadSpeakerVoiceProfileParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.AudioAnalysisLoadSpeakerVoiceProfile(ctx, &params)
}

func (q *Queries) AudioAnalysisLoadSpeechSentimentWindowsArgs(ctx context.Context, arg0 any, arg1 any) (out []*AudioAnalysisLoadSpeechSentimentWindowsRow, err error) {
	var params AudioAnalysisLoadSpeechSentimentWindowsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.AudioAnalysisLoadSpeechSentimentWindows(ctx, &params)
}

func (q *Queries) AudioEditLoadCueStartsArgs(ctx context.Context, arg0 any) (out []byte, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.AudioEditLoadCueStarts(ctx, param)
}

func (q *Queries) AutomationHoldHandleSetAutomationHoldArgs(ctx context.Context, arg0 any) (out []byte, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.AutomationHoldHandleSetAutomationHold(ctx, param)
}

func (q *Queries) AutomationHoldLoadHoldArgs(ctx context.Context, arg0 any) (out []byte, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.AutomationHoldLoadHold(ctx, param)
}

func (q *Queries) AutomationHoldSaveHoldArgs(ctx context.Context, arg0 any, arg1 any) (out int64, err error) {
	var params AutomationHoldSaveHoldParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.AutomationHoldSaveHold(ctx, &params)
}

func (q *Queries) BackfillVideoCreatedArgs(ctx context.Context, arg0 any) (out int64, err error) {
	var param pgtype.Timestamptz
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.BackfillVideoCreated(ctx, param)
}

func (q *Queries) BlobkeyVideoBlobKeyArgs(ctx context.Context, arg0 any) (out *string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.BlobkeyVideoBlobKey(ctx, param)
}

func (q *Queries) CancelStitchRenderJobArgs(ctx context.Context, arg0 any) (out int64, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CancelStitchRenderJob(ctx, param)
}

func (q *Queries) CaptionPresetsResolveCaptionPresetArgs(ctx context.Context, arg0 any) (out []*CaptionPresetsResolveCaptionPresetRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CaptionPresetsResolveCaptionPreset(ctx, param)
}

func (q *Queries) CaptionPresetsValidateCaptionPresetShowArgs(ctx context.Context, arg0 any) (out bool, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CaptionPresetsValidateCaptionPresetShow(ctx, param)
}

func (q *Queries) CaptionPreviewCacheCaptionFrameSourceFingerprintArgs(ctx context.Context, arg0 any) (out []*CaptionPreviewCacheCaptionFrameSourceFingerprintRow, err error) {
	var param []string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CaptionPreviewCacheCaptionFrameSourceFingerprint(ctx, param)
}

func (q *Queries) CaptionPreviewCacheCaptionFrameSourceFingerprint2Args(ctx context.Context, arg0 any) (out []*CaptionPreviewCacheCaptionFrameSourceFingerprint2Row, err error) {
	var param []string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CaptionPreviewCacheCaptionFrameSourceFingerprint2(ctx, param)
}

func (q *Queries) CaptionPreviewCacheCaptionFrameSourceFingerprint3Args(ctx context.Context, arg0 any) (out []*CaptionPreviewCacheCaptionFrameSourceFingerprint3Row, err error) {
	var param []string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CaptionPreviewCacheCaptionFrameSourceFingerprint3(ctx, param)
}

func (q *Queries) CaptionPreviewCaptionPresetOptionsArgs(ctx context.Context, arg0 any) (out []*CaptionPreviewCaptionPresetOptionsRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CaptionPreviewCaptionPresetOptions(ctx, param)
}

func (q *Queries) CatchupReadAutomationHoldArgs(ctx context.Context, arg0 any) (out []byte, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CatchupReadAutomationHold(ctx, param)
}

func (q *Queries) CensorAlignmentAlignExportCensorCuesArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out int64, err error) {
	var params CensorAlignmentAlignExportCensorCuesParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.CensorAlignmentAlignExportCensorCues(ctx, &params)
}

func (q *Queries) CensorAlignmentAlignExportCensorCues2Args(ctx context.Context, arg0 any) (out []byte, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CensorAlignmentAlignExportCensorCues2(ctx, param)
}

func (q *Queries) CensorReexportPrepareArgs(ctx context.Context, arg0 any, arg1 any) (out *CensorReexportPrepareRow, err error) {
	var params CensorReexportPrepareParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.CensorReexportPrepare(ctx, &params)
}

func (q *Queries) CensorReexportPrepare2Args(ctx context.Context, arg0 any) (out []byte, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CensorReexportPrepare2(ctx, param)
}

func (q *Queries) CensorReexportWritePriorityArgs(ctx context.Context, arg0 any, arg1 any) (out int64, err error) {
	var params CensorReexportWritePriorityParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.CensorReexportWritePriority(ctx, &params)
}

func (q *Queries) ChannelVideosArgs(ctx context.Context, arg0 any) (out []*ChannelVideosRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ChannelVideos(ctx, param)
}

func (q *Queries) ChatVideoCountArgs(ctx context.Context, arg0 any) (out int64, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ChatVideoCount(ctx, param)
}

func (q *Queries) ClaimParkedMLJobArgs(ctx context.Context, arg0 any, arg1 any) (out *ClaimParkedMLJobRow, err error) {
	var params ClaimParkedMLJobParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ClaimParkedMLJob(ctx, &params)
}

func (q *Queries) ClippingStitchProjectUpdateResultArgs(ctx context.Context, arg0 any, arg1 any) (out *ClippingStitchProjectUpdateResultRow, err error) {
	var params ClippingStitchProjectUpdateResultParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ClippingStitchProjectUpdateResult(ctx, &params)
}

func (q *Queries) ClustersForChannelArgs(ctx context.Context, arg0 any) (out []*ClustersForChannelRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ClustersForChannel(ctx, param)
}

func (q *Queries) ColorSavePersonColorArgs(ctx context.Context, arg0 any, arg1 any) (out int64, err error) {
	var params ColorSavePersonColorParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ColorSavePersonColor(ctx, &params)
}

func (q *Queries) CompilationInitializeFromLegacyArgs(ctx context.Context, arg0 any, arg1 any) (out *CompilationInitializeFromLegacyRow, err error) {
	var params CompilationInitializeFromLegacyParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.CompilationInitializeFromLegacy(ctx, &params)
}

func (q *Queries) CompilationInitializeFromLegacy2Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any, arg8 any) (err error) {
	var params CompilationInitializeFromLegacy2Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7, arg8}); err != nil {
		return err
	}
	return q.CompilationInitializeFromLegacy2(ctx, &params)
}

func (q *Queries) CompilationQueueCompilationRenderArgs(ctx context.Context, arg0 any, arg1 any) (out *CompilationQueueCompilationRenderRow, err error) {
	var params CompilationQueueCompilationRenderParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.CompilationQueueCompilationRender(ctx, &params)
}

func (q *Queries) CompilationQueueCompilationRender2Args(ctx context.Context, arg0 any, arg1 any) (out *CompilationQueueCompilationRender2Row, err error) {
	var params CompilationQueueCompilationRender2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.CompilationQueueCompilationRender2(ctx, &params)
}

func (q *Queries) CompilationQueueCompilationRender3Args(ctx context.Context, arg0 any, arg1 any) (out pgtype.UUID, err error) {
	var params CompilationQueueCompilationRender3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.CompilationQueueCompilationRender3(ctx, &params)
}

func (q *Queries) CompilationQueueCompilationRender4Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any) (out pgtype.UUID, err error) {
	var params CompilationQueueCompilationRender4Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7}); err != nil {
		return out, err
	}
	return q.CompilationQueueCompilationRender4(ctx, &params)
}

func (q *Queries) CompilationQueueCompilationRender5Args(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CompilationQueueCompilationRender5(ctx, param)
}

func (q *Queries) CountBoundMomentsArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out int64, err error) {
	var params CountBoundMomentsParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.CountBoundMoments(ctx, &params)
}

func (q *Queries) CountVideosIngestedSinceArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out int64, err error) {
	var params CountVideosIngestedSinceParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.CountVideosIngestedSince(ctx, &params)
}

func (q *Queries) CreatorChannelIDsArgs(ctx context.Context, arg0 any) (out []pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CreatorChannelIDs(ctx, param)
}

func (q *Queries) CreatorSpeakersArgs(ctx context.Context, arg0 any, arg1 any) (out []*CreatorSpeakersRow, err error) {
	var params CreatorSpeakersParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.CreatorSpeakers(ctx, &params)
}

func (q *Queries) CreatorsHandleCreatorHostRemoveArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params CreatorsHandleCreatorHostRemoveParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.CreatorsHandleCreatorHostRemove(ctx, &params)
}

func (q *Queries) CreatorsHandleCreatorHostSaveArgs(ctx context.Context, arg0 any) (out bool, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CreatorsHandleCreatorHostSave(ctx, param)
}

func (q *Queries) CreatorsHandleCreatorHostSave2Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params CreatorsHandleCreatorHostSave2Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.CreatorsHandleCreatorHostSave2(ctx, &params)
}

func (q *Queries) CreatorsListCreatorHostRowsArgs(ctx context.Context, arg0 any) (out []*CreatorsListCreatorHostRowsRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CreatorsListCreatorHostRows(ctx, param)
}

func (q *Queries) CreatorsLoadCreatorHostsArgs(ctx context.Context, arg0 any) (out *CreatorsLoadCreatorHostsRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.CreatorsLoadCreatorHosts(ctx, param)
}

func (q *Queries) CurrentMergeAppearancesArgs(ctx context.Context, arg0 any, arg1 any) (out int64, err error) {
	var params CurrentMergeAppearancesParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.CurrentMergeAppearances(ctx, &params)
}

func (q *Queries) DeleteDeleteArgs(ctx context.Context, arg0 any) (out *DeleteDeleteRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.DeleteDelete(ctx, param)
}

func (q *Queries) DeleteDelete2Args(ctx context.Context, arg0 any) (out int64, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.DeleteDelete2(ctx, param)
}

func (q *Queries) DeleteDeleteVideoDBArgs(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.DeleteDeleteVideoDB(ctx, param)
}

func (q *Queries) DeleteMLJobArgs(ctx context.Context, arg0 any) (out int64, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.DeleteMLJob(ctx, param)
}

func (q *Queries) DeleteRemoveClipExportFilesArgs(ctx context.Context, arg0 any) (out []string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.DeleteRemoveClipExportFiles(ctx, param)
}

func (q *Queries) DetectorsDetectCopyPasteCampaignsArgs(ctx context.Context, arg0 any, arg1 any) (out []*DetectorsDetectCopyPasteCampaignsRow, err error) {
	var params DetectorsDetectCopyPasteCampaignsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.DetectorsDetectCopyPasteCampaigns(ctx, &params)
}

func (q *Queries) DetectorsDetectRaidForVideoArgs(ctx context.Context, arg0 any) (out []*DetectorsDetectRaidForVideoRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.DetectorsDetectRaidForVideo(ctx, param)
}

func (q *Queries) DetectorsDetectRaidsArgs(ctx context.Context, arg0 any, arg1 any) (out []pgtype.UUID, err error) {
	var params DetectorsDetectRaidsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.DetectorsDetectRaids(ctx, &params)
}

func (q *Queries) DetectorsDetectSockSuggestionsArgs(ctx context.Context, arg0 any, arg1 any) (out []*DetectorsDetectSockSuggestionsRow, err error) {
	var params DetectorsDetectSockSuggestionsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.DetectorsDetectSockSuggestions(ctx, &params)
}

func (q *Queries) DetectorsFillMissingSimhashesArgs(ctx context.Context, arg0 any) (out []*DetectorsFillMissingSimhashesRow, err error) {
	var param int32
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.DetectorsFillMissingSimhashes(ctx, param)
}

func (q *Queries) DetectorsMaintainCommentedByEdgesArgs(ctx context.Context, arg0 any) (out []*DetectorsMaintainCommentedByEdgesRow, err error) {
	var param int32
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.DetectorsMaintainCommentedByEdges(ctx, param)
}

func (q *Queries) DetectorsRefreshCommenterStylesArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out []*DetectorsRefreshCommenterStylesRow, err error) {
	var params DetectorsRefreshCommenterStylesParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.DetectorsRefreshCommenterStyles(ctx, &params)
}

func (q *Queries) EngagementLoadChannelEngagementArgs(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.EngagementLoadChannelEngagement(ctx, param)
}

func (q *Queries) EngagementLoadChannelEngagement2Args(ctx context.Context, arg0 any) (out *EngagementLoadChannelEngagement2Row, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.EngagementLoadChannelEngagement2(ctx, param)
}

func (q *Queries) EnqueueChapterJobsArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params EnqueueChapterJobsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.EnqueueChapterJobs(ctx, &params)
}

func (q *Queries) EnrollmentPreviewPrepareEnrollmentArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any) (out *EnrollmentPreviewPrepareEnrollmentRow, err error) {
	var params EnrollmentPreviewPrepareEnrollmentParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6}); err != nil {
		return out, err
	}
	return q.EnrollmentPreviewPrepareEnrollment(ctx, &params)
}

func (q *Queries) ExportAccessValidateExportJobAccessArgs(ctx context.Context, arg0 any) (out *ExportAccessValidateExportJobAccessRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ExportAccessValidateExportJobAccess(ctx, param)
}

func (q *Queries) ExportAccessValidateExportJobAccess2Args(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ExportAccessValidateExportJobAccess2(ctx, param)
}

func (q *Queries) ExportAccessValidateExportJobAccess3Args(ctx context.Context, arg0 any, arg1 any) (out bool, err error) {
	var params ExportAccessValidateExportJobAccess3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ExportAccessValidateExportJobAccess3(ctx, &params)
}

func (q *Queries) ExportAccessValidateExportSnapshotJSONArgs(ctx context.Context, arg0 any, arg1 any) (out bool, err error) {
	var params ExportAccessValidateExportSnapshotJSONParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ExportAccessValidateExportSnapshotJSON(ctx, &params)
}

func (q *Queries) ExportWorkerUpsertArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params ExportWorkerUpsertParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.ExportWorkerUpsert(ctx, &params)
}

func (q *Queries) FaceIndexVideoTenantArgs(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.FaceIndexVideoTenant(ctx, param)
}

func (q *Queries) FaceNameNameUnassignedFace2Args(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.FaceNameNameUnassignedFace2(ctx, param)
}

func (q *Queries) FaceNameNameUnassignedFace3Args(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.FaceNameNameUnassignedFace3(ctx, param)
}

func (q *Queries) FaceNameNameUnassignedFace4Args(ctx context.Context, arg0 any) (out bool, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.FaceNameNameUnassignedFace4(ctx, param)
}

func (q *Queries) FaceReconciliationApplyConflictArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (out bool, err error) {
	var params FaceReconciliationApplyConflictParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return out, err
	}
	return q.FaceReconciliationApplyConflict(ctx, &params)
}

func (q *Queries) FaceReconciliationCandidatesArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out []*FaceReconciliationCandidatesRow, err error) {
	var params FaceReconciliationCandidatesParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.FaceReconciliationCandidates(ctx, &params)
}

func (q *Queries) FaceReconciliationReconcileAutomaticFaces2Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (out int64, err error) {
	var params FaceReconciliationReconcileAutomaticFaces2Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return out, err
	}
	return q.FaceReconciliationReconcileAutomaticFaces2(ctx, &params)
}

func (q *Queries) FaceRoutesRegisterFaceRoutes4Args(ctx context.Context, arg0 any) (out *FaceRoutesRegisterFaceRoutes4Row, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.FaceRoutesRegisterFaceRoutes4(ctx, param)
}

func (q *Queries) FaceRoutesRegisterFaceRoutes5Args(ctx context.Context, arg0 any, arg1 any) (out string, err error) {
	var params FaceRoutesRegisterFaceRoutes5Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.FaceRoutesRegisterFaceRoutes5(ctx, &params)
}

func (q *Queries) FinishMLJob2Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (out int64, err error) {
	var params FinishMLJob2Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return out, err
	}
	return q.FinishMLJob2(ctx, &params)
}

func (q *Queries) FrameLaneCountArgs(ctx context.Context, arg0 any) (out *FrameLaneCountRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.FrameLaneCount(ctx, param)
}

func (q *Queries) HomeSetHomeCreatorArgs(ctx context.Context, arg0 any) (out *HomeSetHomeCreatorRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.HomeSetHomeCreator(ctx, param)
}

func (q *Queries) HomeSetHomeCreator2Args(ctx context.Context, arg0 any) (out bool, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.HomeSetHomeCreator2(ctx, param)
}

func (q *Queries) HomeSetHomeCreator3Args(ctx context.Context, arg0 any, arg1 any) (out int64, err error) {
	var params HomeSetHomeCreator3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.HomeSetHomeCreator3(ctx, &params)
}

func (q *Queries) ImportPrepareImportOperationsArgs(ctx context.Context, arg0 any, arg1 any) (out *ImportPrepareImportOperationsRow, err error) {
	var params ImportPrepareImportOperationsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ImportPrepareImportOperations(ctx, &params)
}

func (q *Queries) InvestigateFillCommenterCardCountsArgs(ctx context.Context, arg0 any) (out []*InvestigateFillCommenterCardCountsRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateFillCommenterCardCounts(ctx, param)
}

func (q *Queries) InvestigateFillCommenterCardCounts2Args(ctx context.Context, arg0 any) (out []*InvestigateFillCommenterCardCounts2Row, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateFillCommenterCardCounts2(ctx, param)
}

func (q *Queries) InvestigateHandleInvestigateDismissFlagArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params InvestigateHandleInvestigateDismissFlagParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.InvestigateHandleInvestigateDismissFlag(ctx, &params)
}

func (q *Queries) InvestigateHandleInvestigateLinkCommentersArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params InvestigateHandleInvestigateLinkCommentersParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.InvestigateHandleInvestigateLinkCommenters(ctx, &params)
}

func (q *Queries) InvestigateHandleInvestigateUnwatchArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params InvestigateHandleInvestigateUnwatchParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.InvestigateHandleInvestigateUnwatch(ctx, &params)
}

func (q *Queries) InvestigateHandleInvestigateWatchArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params InvestigateHandleInvestigateWatchParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.InvestigateHandleInvestigateWatch(ctx, &params)
}

func (q *Queries) InvestigateLoadCampaignDetailArgs(ctx context.Context, arg0 any) (out *InvestigateLoadCampaignDetailRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadCampaignDetail(ctx, param)
}

func (q *Queries) InvestigateLoadCampaignDetail2Args(ctx context.Context, arg0 any) (out []*InvestigateLoadCampaignDetail2Row, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadCampaignDetail2(ctx, param)
}

func (q *Queries) InvestigateLoadCommenterActivityArgs(ctx context.Context, arg0 any) (out []*InvestigateLoadCommenterActivityRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadCommenterActivity(ctx, param)
}

func (q *Queries) InvestigateLoadCommenterCampaignsArgs(ctx context.Context, arg0 any) (out []*InvestigateLoadCommenterCampaignsRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadCommenterCampaigns(ctx, param)
}

func (q *Queries) InvestigateLoadCommenterCardsArgs(ctx context.Context, arg0 any) (out []*InvestigateLoadCommenterCardsRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadCommenterCards(ctx, param)
}

func (q *Queries) InvestigateLoadCommenterCommentsArgs(ctx context.Context, arg0 any, arg1 any) (out []*InvestigateLoadCommenterCommentsRow, err error) {
	var params InvestigateLoadCommenterCommentsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.InvestigateLoadCommenterComments(ctx, &params)
}

func (q *Queries) InvestigateLoadCommenterDossierArgs(ctx context.Context, arg0 any) (out *InvestigateLoadCommenterDossierRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadCommenterDossier(ctx, param)
}

func (q *Queries) InvestigateLoadCommenterDossier2Args(ctx context.Context, arg0 any, arg1 any) (out bool, err error) {
	var params InvestigateLoadCommenterDossier2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.InvestigateLoadCommenterDossier2(ctx, &params)
}

func (q *Queries) InvestigateLoadCommenterDossier3Args(ctx context.Context, arg0 any) (out *InvestigateLoadCommenterDossier3Row, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadCommenterDossier3(ctx, param)
}

func (q *Queries) InvestigateLoadCommenterDossier4Args(ctx context.Context, arg0 any) (out int64, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadCommenterDossier4(ctx, param)
}

func (q *Queries) InvestigateLoadCommenterFlagsArgs(ctx context.Context, arg0 any) (out []*InvestigateLoadCommenterFlagsRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadCommenterFlags(ctx, param)
}

func (q *Queries) InvestigateLoadCommenterNamesArgs(ctx context.Context, arg0 any) (out []*InvestigateLoadCommenterNamesRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadCommenterNames(ctx, param)
}

func (q *Queries) InvestigateLoadInvestigateGraphEdges2Args(ctx context.Context, arg0 any) (out []*InvestigateLoadInvestigateGraphEdges2Row, err error) {
	var param []pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadInvestigateGraphEdges2(ctx, param)
}

func (q *Queries) InvestigateLoadRecentCampaignsArgs(ctx context.Context, arg0 any) (out []*InvestigateLoadRecentCampaignsRow, err error) {
	var param int32
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadRecentCampaigns(ctx, param)
}

func (q *Queries) InvestigateLoadStyleSuggestionsArgs(ctx context.Context, arg0 any) (out []*InvestigateLoadStyleSuggestionsRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadStyleSuggestions(ctx, param)
}

func (q *Queries) InvestigateLoadWatchlistArgs(ctx context.Context, arg0 any) (out []*InvestigateLoadWatchlistRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.InvestigateLoadWatchlist(ctx, param)
}

func (q *Queries) KeepMomentsArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out int64, err error) {
	var params KeepMomentsParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.KeepMoments(ctx, &params)
}

func (q *Queries) LibraryScopeMineVideosEmptyArgs(ctx context.Context, arg0 any) (out bool, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.LibraryScopeMineVideosEmpty(ctx, param)
}

func (q *Queries) LibraryScopeStitchProjectsEmptyArgs(ctx context.Context, arg0 any) (out bool, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.LibraryScopeStitchProjectsEmpty(ctx, param)
}

func (q *Queries) ListCallerStitchRenderJobsArgs(ctx context.Context, arg0 any, arg1 any) (out []*ListCallerStitchRenderJobsRow, err error) {
	var params ListCallerStitchRenderJobsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ListCallerStitchRenderJobs(ctx, &params)
}

func (q *Queries) ListCommenterNetworkNodes2Args(ctx context.Context, arg0 any) (out []*ListCommenterNetworkNodes2Row, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ListCommenterNetworkNodes2(ctx, param)
}

func (q *Queries) ListLoadHomeArgs(ctx context.Context, arg0 any) (out []*ListLoadHomeRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ListLoadHome(ctx, param)
}

func (q *Queries) ListLoadHome2Args(ctx context.Context, arg0 any) (out int64, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ListLoadHome2(ctx, param)
}

func (q *Queries) ListStubExamplesArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out []string, err error) {
	var params ListStubExamplesParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.ListStubExamples(ctx, &params)
}

func (q *Queries) ListTreeCountsArgs(ctx context.Context, arg0 any) (out []*ListTreeCountsRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ListTreeCounts(ctx, param)
}

func (q *Queries) LivePreviewLiveTimelineArgs(ctx context.Context, arg0 any) (out *LivePreviewLiveTimelineRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.LivePreviewLiveTimeline(ctx, param)
}

func (q *Queries) LockProjectOwnerArgs(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.LockProjectOwner(ctx, param)
}

func (q *Queries) MatchTagPeopleArgs(ctx context.Context, arg0 any) (out []*MatchTagPeopleRow, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.MatchTagPeople(ctx, param)
}

func (q *Queries) MediaStoreAddAssetArgs(ctx context.Context, arg0 any, arg1 any) (out pgtype.UUID, err error) {
	var params MediaStoreAddAssetParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.MediaStoreAddAsset(ctx, &params)
}

func (q *Queries) MediaStoreAddAsset2Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any) (out *MediaStoreAddAsset2Row, err error) {
	var params MediaStoreAddAsset2Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7}); err != nil {
		return out, err
	}
	return q.MediaStoreAddAsset2(ctx, &params)
}

func (q *Queries) MediaStoreGetAssetArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out *MediaStoreGetAssetRow, err error) {
	var params MediaStoreGetAssetParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.MediaStoreGetAsset(ctx, &params)
}

func (q *Queries) MirrorsCommitArgs(ctx context.Context, arg0 any) (out *MirrorsCommitRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.MirrorsCommit(ctx, param)
}

func (q *Queries) MirrorsCommit3Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any) (err error) {
	var params MirrorsCommit3Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5}); err != nil {
		return err
	}
	return q.MirrorsCommit3(ctx, &params)
}

func (q *Queries) MirrorsCommit4Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.MirrorsCommit4(ctx, param)
}

func (q *Queries) MirrorsCommit5Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.MirrorsCommit5(ctx, param)
}

func (q *Queries) MirrorsExistingArgs(ctx context.Context, arg0 any) (out *MirrorsExistingRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.MirrorsExisting(ctx, param)
}

func (q *Queries) MirrorsRelatedArgs(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.MirrorsRelated(ctx, param)
}

func (q *Queries) MirrorsRelated2Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (out []*MirrorsRelated2Row, err error) {
	var params MirrorsRelated2Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.MirrorsRelated2(ctx, &params)
}

func (q *Queries) MlJobsRecordRuntimeHealthTxArgs(ctx context.Context, arg0 any) (out int32, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.MlJobsRecordRuntimeHealthTx(ctx, param)
}

func (q *Queries) MomentsMoveMomentsArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params MomentsMoveMomentsParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.MomentsMoveMoments(ctx, &params)
}

func (q *Queries) MomentsMoveMoments2Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params MomentsMoveMoments2Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.MomentsMoveMoments2(ctx, &params)
}

func (q *Queries) MomentsNoteTxArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (out *MomentsNoteTxRow, err error) {
	var params MomentsNoteTxParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return out, err
	}
	return q.MomentsNoteTx(ctx, &params)
}

func (q *Queries) MomentsSoftDeleteArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out *MomentsSoftDeleteRow, err error) {
	var params MomentsSoftDeleteParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.MomentsSoftDelete(ctx, &params)
}

func (q *Queries) MomentsSoftDelete2Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params MomentsSoftDelete2Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.MomentsSoftDelete2(ctx, &params)
}

func (q *Queries) MomentsSoftDelete3Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (out int32, err error) {
	var params MomentsSoftDelete3Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.MomentsSoftDelete3(ctx, &params)
}

func (q *Queries) MoveMomentsArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (out int64, err error) {
	var params MoveMomentsParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return out, err
	}
	return q.MoveMoments(ctx, &params)
}

func (q *Queries) MulticamQueueInsertMulticamJobArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params MulticamQueueInsertMulticamJobParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.MulticamQueueInsertMulticamJob(ctx, &params)
}

func (q *Queries) OsintAssertCommenterLinkMCPArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params OsintAssertCommenterLinkMCPParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.OsintAssertCommenterLinkMCP(ctx, &params)
}

func (q *Queries) OsintDismissOSINTFlagMCPArgs(ctx context.Context, arg0 any, arg1 any) (out int64, err error) {
	var params OsintDismissOSINTFlagMCPParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.OsintDismissOSINTFlagMCP(ctx, &params)
}

func (q *Queries) OsintGetCommenterMCPArgs(ctx context.Context, arg0 any) (out *OsintGetCommenterMCPRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.OsintGetCommenterMCP(ctx, param)
}

func (q *Queries) OsintGetCommenterMCP2Args(ctx context.Context, arg0 any) (out *OsintGetCommenterMCP2Row, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.OsintGetCommenterMCP2(ctx, param)
}

func (q *Queries) OsintGetVideoCommentToneMCPArgs(ctx context.Context, arg0 any) (out *OsintGetVideoCommentToneMCPRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.OsintGetVideoCommentToneMCP(ctx, param)
}

func (q *Queries) OsintGetVideoCommentToneMCP2Args(ctx context.Context, arg0 any) (out []*OsintGetVideoCommentToneMCP2Row, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.OsintGetVideoCommentToneMCP2(ctx, param)
}

func (q *Queries) OsintGetVideoSpeechToneMCPArgs(ctx context.Context, arg0 any) (out []*OsintGetVideoSpeechToneMCPRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.OsintGetVideoSpeechToneMCP(ctx, param)
}

func (q *Queries) OsintListCommenterCommentsMCPArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out []*OsintListCommenterCommentsMCPRow, err error) {
	var params OsintListCommenterCommentsMCPParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.OsintListCommenterCommentsMCP(ctx, &params)
}

func (q *Queries) OsintQueryCommenterEvidenceArgs(ctx context.Context, arg0 any, arg1 any) (out []*OsintQueryCommenterEvidenceRow, err error) {
	var params OsintQueryCommenterEvidenceParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.OsintQueryCommenterEvidence(ctx, &params)
}

func (q *Queries) OsintQueryStyleNeighborsArgs(ctx context.Context, arg0 any) (out []*OsintQueryStyleNeighborsRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.OsintQueryStyleNeighbors(ctx, param)
}

func (q *Queries) OsintRunEnqueueOSINTJobArgs(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.OsintRunEnqueueOSINTJob(ctx, param)
}

func (q *Queries) OsintUnwatchCommenterMCPArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params OsintUnwatchCommenterMCPParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.OsintUnwatchCommenterMCP(ctx, &params)
}

func (q *Queries) OsintWatchCommenterMCPArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params OsintWatchCommenterMCPParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.OsintWatchCommenterMCP(ctx, &params)
}

func (q *Queries) ParentOwnerArgs(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ParentOwner(ctx, param)
}

func (q *Queries) ParkMLKindArgs(ctx context.Context, arg0 any) (err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.ParkMLKind(ctx, param)
}

func (q *Queries) ParkRuntimeJobsArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params ParkRuntimeJobsParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.ParkRuntimeJobs(ctx, &params)
}

func (q *Queries) PeopleHubHandlePersonPageArgs(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.PeopleHubHandlePersonPage(ctx, param)
}

func (q *Queries) PeopleHubHydratePersonVideoTurnsArgs(ctx context.Context, arg0 any) (out []*PeopleHubHydratePersonVideoTurnsRow, err error) {
	var param []pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.PeopleHubHydratePersonVideoTurns(ctx, param)
}

func (q *Queries) PeopleHubLoadSimilarPersonCandidatesArgs(ctx context.Context, arg0 any, arg1 any) (out []*PeopleHubLoadSimilarPersonCandidatesRow, err error) {
	var params PeopleHubLoadSimilarPersonCandidatesParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.PeopleHubLoadSimilarPersonCandidates(ctx, &params)
}

func (q *Queries) PeopleListFacePickerPeopleArgs(ctx context.Context, arg0 any, arg1 any) (out []*PeopleListFacePickerPeopleRow, err error) {
	var params PeopleListFacePickerPeopleParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.PeopleListFacePickerPeople(ctx, &params)
}

func (q *Queries) PeopleListUnassignedFaceReviewArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out []*PeopleListUnassignedFaceReviewRow, err error) {
	var params PeopleListUnassignedFaceReviewParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.PeopleListUnassignedFaceReview(ctx, &params)
}

func (q *Queries) PeopleQuickNameHandlePersonQuickNameArgs(ctx context.Context, arg0 any, arg1 any) (out []*PeopleQuickNameHandlePersonQuickNameRow, err error) {
	var params PeopleQuickNameHandlePersonQuickNameParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.PeopleQuickNameHandlePersonQuickName(ctx, &params)
}

func (q *Queries) PeopleVoiceLoadPersonVoicePanels2Args(ctx context.Context, arg0 any, arg1 any) (out []*PeopleVoiceLoadPersonVoicePanels2Row, err error) {
	var params PeopleVoiceLoadPersonVoicePanels2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.PeopleVoiceLoadPersonVoicePanels2(ctx, &params)
}

func (q *Queries) PeopleVoiceResolvePersonVoiceSelectionArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (out *PeopleVoiceResolvePersonVoiceSelectionRow, err error) {
	var params PeopleVoiceResolvePersonVoiceSelectionParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return out, err
	}
	return q.PeopleVoiceResolvePersonVoiceSelection(ctx, &params)
}

func (q *Queries) PersonAppearancesArgs(ctx context.Context, arg0 any, arg1 any) (out []*PersonAppearancesRow, err error) {
	var params PersonAppearancesParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.PersonAppearances(ctx, &params)
}

func (q *Queries) PersonMergeMergeAliasesArgs(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.PersonMergeMergeAliases(ctx, param)
}

func (q *Queries) PersonMergeMergePersonRowsArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergePersonRowsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows(ctx, &params)
}

func (q *Queries) PersonMergeMergePersonRows10Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows10(ctx, param)
}

func (q *Queries) PersonMergeMergePersonRows12Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows12(ctx, param)
}

func (q *Queries) PersonMergeMergePersonRows13Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergePersonRows13Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows13(ctx, &params)
}

func (q *Queries) PersonMergeMergePersonRows14Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergePersonRows14Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows14(ctx, &params)
}

func (q *Queries) PersonMergeMergePersonRows16Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any) (err error) {
	var params PersonMergeMergePersonRows16Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6}); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows16(ctx, &params)
}

func (q *Queries) PersonMergeMergePersonRows17Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergePersonRows17Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows17(ctx, &params)
}

func (q *Queries) PersonMergeMergePersonRows2Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergePersonRows2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows2(ctx, &params)
}

func (q *Queries) PersonMergeMergePersonRows3Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergePersonRows3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows3(ctx, &params)
}

func (q *Queries) PersonMergeMergePersonRows4Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergePersonRows4Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows4(ctx, &params)
}

func (q *Queries) PersonMergeMergePersonRows5Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergePersonRows5Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows5(ctx, &params)
}

func (q *Queries) PersonMergeMergePersonRows6Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergePersonRows6Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows6(ctx, &params)
}

func (q *Queries) PersonMergeMergePersonRows8Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergePersonRows8Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergePersonRows8(ctx, &params)
}

func (q *Queries) PersonMergeMergeProfileMatchesArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergeProfileMatchesParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergeProfileMatches(ctx, &params)
}

func (q *Queries) PersonMergeMergeProfileMatches2Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergeProfileMatches2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergeProfileMatches2(ctx, &params)
}

func (q *Queries) PersonMergeMergeProfileMatches3Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergeProfileMatches3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergeProfileMatches3(ctx, &params)
}

func (q *Queries) PersonMergeMergeProfileReferencesArgs(ctx context.Context, arg0 any) (out []*PersonMergeMergeProfileReferencesRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.PersonMergeMergeProfileReferences(ctx, param)
}

func (q *Queries) PersonMergeMergeProfileReferences2Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any) (out pgtype.UUID, err error) {
	var params PersonMergeMergeProfileReferences2Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6}); err != nil {
		return out, err
	}
	return q.PersonMergeMergeProfileReferences2(ctx, &params)
}

func (q *Queries) PersonMergeMergeProfileReferences3Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergeProfileReferences3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergeProfileReferences3(ctx, &params)
}

func (q *Queries) PersonMergeMergeProfileReferences4Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergeProfileReferences4Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergeProfileReferences4(ctx, &params)
}

func (q *Queries) PersonMergeMergeProfileReferences6Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.PersonMergeMergeProfileReferences6(ctx, param)
}

func (q *Queries) PersonMergeMergeShowsArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergeShowsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergeShows(ctx, &params)
}

func (q *Queries) PersonMergeMergeVoiceProfilesArgs(ctx context.Context, arg0 any, arg1 any) (out []*PersonMergeMergeVoiceProfilesRow, err error) {
	var params PersonMergeMergeVoiceProfilesParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.PersonMergeMergeVoiceProfiles(ctx, &params)
}

func (q *Queries) PersonMergeMergeVoiceProfiles2Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params PersonMergeMergeVoiceProfiles2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.PersonMergeMergeVoiceProfiles2(ctx, &params)
}

func (q *Queries) PersonMergeMergeVoiceProfiles4Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.PersonMergeMergeVoiceProfiles4(ctx, param)
}

func (q *Queries) PersonReferencesArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out []*PersonReferencesRow, err error) {
	var params PersonReferencesParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.PersonReferences(ctx, &params)
}

func (q *Queries) PersonVoiceChoicesArgs(ctx context.Context, arg0 any, arg1 any) (out []*PersonVoiceChoicesRow, err error) {
	var params PersonVoiceChoicesParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.PersonVoiceChoices(ctx, &params)
}

func (q *Queries) ProjectVariantsMcpAttachProjectVariantsArgs(ctx context.Context, arg0 any) (out *ProjectVariantsMcpAttachProjectVariantsRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ProjectVariantsMcpAttachProjectVariants(ctx, param)
}

func (q *Queries) ProjectVariantsSaveProjectVariantArgs(ctx context.Context, arg0 any, arg1 any) (out []byte, err error) {
	var params ProjectVariantsSaveProjectVariantParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ProjectVariantsSaveProjectVariant(ctx, &params)
}

func (q *Queries) ProjectVariantsSaveProjectVariant2Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params ProjectVariantsSaveProjectVariant2Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.ProjectVariantsSaveProjectVariant2(ctx, &params)
}

func (q *Queries) PublishPolicyPublishArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params PublishPolicyPublishParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.PublishPolicyPublish(ctx, &params)
}

func (q *Queries) PurgeClipExportPathsForVideoArgs(ctx context.Context, arg0 any) (out []string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.PurgeClipExportPathsForVideo(ctx, param)
}

func (q *Queries) QueryCreateArgs(ctx context.Context, arg0 any) (out *QueryCreateRow, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.QueryCreate(ctx, param)
}

func (q *Queries) QueryLinkWikiArgs(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.QueryLinkWiki(ctx, param)
}

func (q *Queries) QueryLinkWiki2Args(ctx context.Context, arg0 any, arg1 any) (out string, err error) {
	var params QueryLinkWiki2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.QueryLinkWiki2(ctx, &params)
}

func (q *Queries) QueryLinkWiki3Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params QueryLinkWiki3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.QueryLinkWiki3(ctx, &params)
}

func (q *Queries) QueryLinkWiki4Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params QueryLinkWiki4Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.QueryLinkWiki4(ctx, &params)
}

func (q *Queries) QueryUpdateArgs(ctx context.Context, arg0 any) (out *QueryUpdateRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.QueryUpdate(ctx, param)
}

func (q *Queries) QueryUpdate2Args(ctx context.Context, arg0 any, arg1 any) (out int64, err error) {
	var params QueryUpdate2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.QueryUpdate2(ctx, &params)
}

func (q *Queries) RearmDirtyArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params RearmDirtyParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.RearmDirty(ctx, &params)
}

func (q *Queries) RefreshTopicStatsArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params RefreshTopicStatsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.RefreshTopicStats(ctx, &params)
}

func (q *Queries) ReleaseRuntimeJobsArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params ReleaseRuntimeJobsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.ReleaseRuntimeJobs(ctx, &params)
}

func (q *Queries) RenderJobsGetRenderJobArgs(ctx context.Context, arg0 any, arg1 any) (out *RenderJobsGetRenderJobRow, err error) {
	var params RenderJobsGetRenderJobParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.RenderJobsGetRenderJob(ctx, &params)
}

func (q *Queries) RenderJobsListRenderJobsArgs(ctx context.Context, arg0 any, arg1 any) (out []pgtype.UUID, err error) {
	var params RenderJobsListRenderJobsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.RenderJobsListRenderJobs(ctx, &params)
}

func (q *Queries) RenderJobsQueueRender2Args(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.RenderJobsQueueRender2(ctx, param)
}

func (q *Queries) RenderJobsQueueRender4Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (out *RenderJobsQueueRender4Row, err error) {
	var params RenderJobsQueueRender4Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.RenderJobsQueueRender4(ctx, &params)
}

func (q *Queries) RenderJobsQueueRender5Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any, arg8 any, arg9 any, arg10 any, arg11 any, arg12 any, arg13 any, arg14 any, arg15 any) (out *RenderJobsQueueRender5Row, err error) {
	var params RenderJobsQueueRender5Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7, arg8, arg9, arg10, arg11, arg12, arg13, arg14, arg15}); err != nil {
		return out, err
	}
	return q.RenderJobsQueueRender5(ctx, &params)
}

func (q *Queries) RenderJobsRenderJobRevisionByOperationKeyArgs(ctx context.Context, arg0 any, arg1 any) (out *int64, err error) {
	var params RenderJobsRenderJobRevisionByOperationKeyParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.RenderJobsRenderJobRevisionByOperationKey(ctx, &params)
}

func (q *Queries) RenderSnapshotBuildRenderSnapshotWithAssetsArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out *RenderSnapshotBuildRenderSnapshotWithAssetsRow, err error) {
	var params RenderSnapshotBuildRenderSnapshotWithAssetsParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.RenderSnapshotBuildRenderSnapshotWithAssets(ctx, &params)
}

func (q *Queries) RequeueChapterJobsArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params RequeueChapterJobsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.RequeueChapterJobs(ctx, &params)
}

func (q *Queries) ResolveProjectRangesArgs(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ResolveProjectRanges(ctx, param)
}

func (q *Queries) ResolveResolveStoredTx2Args(ctx context.Context, arg0 any, arg1 any) (out []byte, err error) {
	var params ResolveResolveStoredTx2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ResolveResolveStoredTx2(ctx, &params)
}

func (q *Queries) ResolveSourceIDsArgs(ctx context.Context, arg0 any) (out []pgtype.UUID, err error) {
	var param []pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ResolveSourceIDs(ctx, param)
}

func (q *Queries) RestoreLastSummaryArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out string, err error) {
	var params RestoreLastSummaryParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.RestoreLastSummary(ctx, &params)
}

func (q *Queries) RestoreRevisionArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out int32, err error) {
	var params RestoreRevisionParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.RestoreRevision(ctx, &params)
}

func (q *Queries) RestoreTombstoneArgs(ctx context.Context, arg0 any, arg1 any) (out int32, err error) {
	var params RestoreTombstoneParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.RestoreTombstone(ctx, &params)
}

func (q *Queries) RestoreUpdateArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (out int64, err error) {
	var params RestoreUpdateParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return out, err
	}
	return q.RestoreUpdate(ctx, &params)
}

func (q *Queries) SegmentsArgs(ctx context.Context, arg0 any, arg1 any) (out []*SegmentsRow, err error) {
	var params SegmentsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.Segments(ctx, &params)
}

func (q *Queries) SegmentsShowCastArgs(ctx context.Context, arg0 any) (out bool, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.SegmentsShowCast(ctx, param)
}

func (q *Queries) SelectionSelectFaceIndexArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out bool, err error) {
	var params SelectionSelectFaceIndexParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.SelectionSelectFaceIndex(ctx, &params)
}

func (q *Queries) SelectionSelectFaceIndex2Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (out bool, err error) {
	var params SelectionSelectFaceIndex2Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.SelectionSelectFaceIndex2(ctx, &params)
}

func (q *Queries) ServiceAssignArgs(ctx context.Context, arg0 any, arg1 any) (out bool, err error) {
	var params ServiceAssignParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ServiceAssign(ctx, &params)
}

func (q *Queries) ServiceAssign2Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any) (out *ServiceAssign2Row, err error) {
	var params ServiceAssign2Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5}); err != nil {
		return out, err
	}
	return q.ServiceAssign2(ctx, &params)
}

func (q *Queries) ServiceAssign3Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any) (out pgtype.UUID, err error) {
	var params ServiceAssign3Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5}); err != nil {
		return out, err
	}
	return q.ServiceAssign3(ctx, &params)
}

func (q *Queries) ServiceAssign4Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params ServiceAssign4Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.ServiceAssign4(ctx, &params)
}

func (q *Queries) ServiceAssign5Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params ServiceAssign5Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.ServiceAssign5(ctx, &params)
}

func (q *Queries) ServiceCancelArgs(ctx context.Context, arg0 any) (out int64, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ServiceCancel(ctx, param)
}

func (q *Queries) ServiceControlArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (out int64, err error) {
	var params ServiceControlParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return out, err
	}
	return q.ServiceControl(ctx, &params)
}

func (q *Queries) ServiceControl2Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params ServiceControl2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.ServiceControl2(ctx, &params)
}

func (q *Queries) ServiceControl3Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params ServiceControl3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.ServiceControl3(ctx, &params)
}

func (q *Queries) ServiceControl4Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params ServiceControl4Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.ServiceControl4(ctx, &params)
}

func (q *Queries) ServiceDetailArgs(ctx context.Context, arg0 any) (out []*ServiceDetailRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ServiceDetail(ctx, param)
}

func (q *Queries) ServiceEnsurePositionAvailableArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out bool, err error) {
	var params ServiceEnsurePositionAvailableParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.ServiceEnsurePositionAvailable(ctx, &params)
}

func (q *Queries) ServiceEvent2Args(ctx context.Context, arg0 any) (out string, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ServiceEvent2(ctx, param)
}

func (q *Queries) ServiceEvent3Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any, arg8 any) (out int64, err error) {
	var params ServiceEvent3Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7, arg8}); err != nil {
		return out, err
	}
	return q.ServiceEvent3(ctx, &params)
}

func (q *Queries) ServiceExplicitCountArgs(ctx context.Context, arg0 any) (out int32, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ServiceExplicitCount(ctx, param)
}

func (q *Queries) ServiceFinishArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any) (out int64, err error) {
	var params ServiceFinishParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5}); err != nil {
		return out, err
	}
	return q.ServiceFinish(ctx, &params)
}

func (q *Queries) ServiceFinish2Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.ServiceFinish2(ctx, param)
}

func (q *Queries) ServiceFinish3Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params ServiceFinish3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.ServiceFinish3(ctx, &params)
}

func (q *Queries) ServiceFinish4Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params ServiceFinish4Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.ServiceFinish4(ctx, &params)
}

func (q *Queries) ServiceHeartbeatArgs(ctx context.Context, arg0 any, arg1 any) (out int64, err error) {
	var params ServiceHeartbeatParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ServiceHeartbeat(ctx, &params)
}

func (q *Queries) ServiceLinkArgs(ctx context.Context, arg0 any, arg1 any) (out *ServiceLinkRow, err error) {
	var params ServiceLinkParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ServiceLink(ctx, &params)
}

func (q *Queries) ServiceLockVideoArgs(ctx context.Context, arg0 any, arg1 any) (out pgtype.UUID, err error) {
	var params ServiceLockVideoParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ServiceLockVideo(ctx, &params)
}

func (q *Queries) ServiceLockVideoReadArgs(ctx context.Context, arg0 any, arg1 any) (out pgtype.UUID, err error) {
	var params ServiceLockVideoReadParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ServiceLockVideoRead(ctx, &params)
}

func (q *Queries) ServiceMutateArgs(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ServiceMutate(ctx, param)
}

func (q *Queries) ServiceNext4Args(ctx context.Context, arg0 any) (out *ServiceNext4Row, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ServiceNext4(ctx, param)
}

func (q *Queries) ServicePlanLinkArgs(ctx context.Context, arg0 any, arg1 any) (out *ServicePlanLinkRow, err error) {
	var params ServicePlanLinkParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ServicePlanLink(ctx, &params)
}

func (q *Queries) ServicePlanUnlinkArgs(ctx context.Context, arg0 any, arg1 any) (out bool, err error) {
	var params ServicePlanUnlinkParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ServicePlanUnlink(ctx, &params)
}

func (q *Queries) ServiceRecentEventsArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out []*ServiceRecentEventsRow, err error) {
	var params ServiceRecentEventsParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.ServiceRecentEvents(ctx, &params)
}

func (q *Queries) ServiceReorder3Args(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ServiceReorder3(ctx, param)
}

func (q *Queries) ServiceReorder4Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params ServiceReorder4Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.ServiceReorder4(ctx, &params)
}

func (q *Queries) ServiceReorder5Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params ServiceReorder5Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.ServiceReorder5(ctx, &params)
}

func (q *Queries) ServiceReplaceLegacyArgs(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.ServiceReplaceLegacy(ctx, param)
}

func (q *Queries) ServiceReplaceLegacy2Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params ServiceReplaceLegacy2Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.ServiceReplaceLegacy2(ctx, &params)
}

func (q *Queries) ServiceRetryArgs(ctx context.Context, arg0 any) (out int64, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ServiceRetry(ctx, param)
}

func (q *Queries) ServiceStartArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (out pgtype.UUID, err error) {
	var params ServiceStartParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return out, err
	}
	return q.ServiceStart(ctx, &params)
}

func (q *Queries) ServiceStart2Args(ctx context.Context, arg0 any) (out int64, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ServiceStart2(ctx, param)
}

func (q *Queries) ServiceStart3Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any) (out pgtype.UUID, err error) {
	var params ServiceStart3Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6}); err != nil {
		return out, err
	}
	return q.ServiceStart3(ctx, &params)
}

func (q *Queries) ServiceStart4Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params ServiceStart4Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.ServiceStart4(ctx, &params)
}

func (q *Queries) ServiceUndo3Args(ctx context.Context, arg0 any, arg1 any) (out []*ServiceUndo3Row, err error) {
	var params ServiceUndo3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ServiceUndo3(ctx, &params)
}

func (q *Queries) ServiceUnlinkArgs(ctx context.Context, arg0 any, arg1 any) (out bool, err error) {
	var params ServiceUnlinkParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ServiceUnlink(ctx, &params)
}

func (q *Queries) ServiceUnlink2Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params ServiceUnlink2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.ServiceUnlink2(ctx, &params)
}

func (q *Queries) ServiceValidateArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out bool, err error) {
	var params ServiceValidateParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.ServiceValidate(ctx, &params)
}

func (q *Queries) ServiceValidateShowArgs(ctx context.Context, arg0 any) (out bool, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ServiceValidateShow(ctx, param)
}

func (q *Queries) ServiceVideoTenantArgs(ctx context.Context, arg0 any, arg1 any) (out pgtype.UUID, err error) {
	var params ServiceVideoTenantParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ServiceVideoTenant(ctx, &params)
}

func (q *Queries) SetParentArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out int64, err error) {
	var params SetParentParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.SetParent(ctx, &params)
}

func (q *Queries) SetYouTubeIDArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out int64, err error) {
	var params SetYouTubeIDParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.SetYouTubeID(ctx, &params)
}

func (q *Queries) SharingCopyShared2Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params SharingCopyShared2Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.SharingCopyShared2(ctx, &params)
}

func (q *Queries) SharingSharedSnapshotArgs(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.SharingSharedSnapshot(ctx, param)
}

func (q *Queries) SharingSharedSnapshot2Args(ctx context.Context, arg0 any) (out *SharingSharedSnapshot2Row, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.SharingSharedSnapshot2(ctx, param)
}

func (q *Queries) SharingSharedSnapshot3Args(ctx context.Context, arg0 any, arg1 any) (out bool, err error) {
	var params SharingSharedSnapshot3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.SharingSharedSnapshot3(ctx, &params)
}

func (q *Queries) ShowAddAddShowArgs(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ShowAddAddShow(ctx, param)
}

func (q *Queries) ShowAddAddShow2Args(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ShowAddAddShow2(ctx, param)
}

func (q *Queries) ShowAddAddShow3Args(ctx context.Context, arg0 any) (out []pgtype.UUID, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ShowAddAddShow3(ctx, param)
}

func (q *Queries) ShowAddAddShow4Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params ShowAddAddShow4Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.ShowAddAddShow4(ctx, &params)
}

func (q *Queries) ShowAddAddShow5Args(ctx context.Context, arg0 any) (out bool, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ShowAddAddShow5(ctx, param)
}

func (q *Queries) ShowAddAddShow6Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (out int64, err error) {
	var params ShowAddAddShow6Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.ShowAddAddShow6(ctx, &params)
}

func (q *Queries) ShowAddAddShow7Args(ctx context.Context, arg0 any) (out bool, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ShowAddAddShow7(ctx, param)
}

func (q *Queries) ShowSegmentsSuggestShowSegmentsArgs(ctx context.Context, arg0 any) (out []byte, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.ShowSegmentsSuggestShowSegments(ctx, param)
}

func (q *Queries) SpeakerIdentityPersonByIDArgs(ctx context.Context, arg0 any) (out *SpeakerIdentityPersonByIDRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.SpeakerIdentityPersonByID(ctx, param)
}

func (q *Queries) SpeakerPersonColorsArgs(ctx context.Context, arg0 any) (out []*SpeakerPersonColorsRow, err error) {
	var param []pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.SpeakerPersonColors(ctx, param)
}

func (q *Queries) SpeakersLookupTagPersonArgs(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.SpeakersLookupTagPerson(ctx, param)
}

func (q *Queries) StatusArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (out []*StatusRow, err error) {
	var params StatusParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return out, err
	}
	return q.Status(ctx, &params)
}

func (q *Queries) StitchBackfillLegacyStitchSettings2Args(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StitchBackfillLegacyStitchSettings2(ctx, param)
}

func (q *Queries) StitchBackfillLegacyStitchSettings3Args(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StitchBackfillLegacyStitchSettings3(ctx, param)
}

func (q *Queries) StitchBackfillLegacyStitchSettings4Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.StitchBackfillLegacyStitchSettings4(ctx, param)
}

func (q *Queries) StitchBackfillLegacyStitchSettings5Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StitchBackfillLegacyStitchSettings5Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StitchBackfillLegacyStitchSettings5(ctx, &params)
}

func (q *Queries) StitchBackfillLegacyStitchSettings6Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StitchBackfillLegacyStitchSettings6Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StitchBackfillLegacyStitchSettings6(ctx, &params)
}

func (q *Queries) StitchCleanupOneSupersededExportArgs(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StitchCleanupOneSupersededExport(ctx, param)
}

func (q *Queries) StitchCleanupOneSupersededExport2Args(ctx context.Context, arg0 any) (out *StitchCleanupOneSupersededExport2Row, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StitchCleanupOneSupersededExport2(ctx, param)
}

func (q *Queries) StitchCleanupOneSupersededExport3Args(ctx context.Context, arg0 any, arg1 any) (out *bool, err error) {
	var params StitchCleanupOneSupersededExport3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StitchCleanupOneSupersededExport3(ctx, &params)
}

func (q *Queries) StitchCleanupOneSupersededExport4Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.StitchCleanupOneSupersededExport4(ctx, param)
}

func (q *Queries) StitchCleanupOneSupersededExport5Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.StitchCleanupOneSupersededExport5(ctx, param)
}

func (q *Queries) StitchCleanupOneSupersededExport6Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StitchCleanupOneSupersededExport6Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StitchCleanupOneSupersededExport6(ctx, &params)
}

func (q *Queries) StitchCleanupOneSupersededExport7Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.StitchCleanupOneSupersededExport7(ctx, param)
}

func (q *Queries) StitchCleanupSupersededExportFilesArgs(ctx context.Context, arg0 any, arg1 any) (out []*StitchCleanupSupersededExportFilesRow, err error) {
	var params StitchCleanupSupersededExportFilesParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StitchCleanupSupersededExportFiles(ctx, &params)
}

func (q *Queries) StitchDeleteDeleteClipsMCPArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StitchDeleteDeleteClipsMCPParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StitchDeleteDeleteClipsMCP(ctx, &params)
}

func (q *Queries) StitchDeleteDeleteStitchProjectAndOrphansArgs(ctx context.Context, arg0 any, arg1 any) (out *StitchDeleteDeleteStitchProjectAndOrphansRow, err error) {
	var params StitchDeleteDeleteStitchProjectAndOrphansParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StitchDeleteDeleteStitchProjectAndOrphans(ctx, &params)
}

func (q *Queries) StitchDeleteDeleteStitchProjectAndOrphans2Args(ctx context.Context, arg0 any, arg1 any) (out int64, err error) {
	var params StitchDeleteDeleteStitchProjectAndOrphans2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StitchDeleteDeleteStitchProjectAndOrphans2(ctx, &params)
}

func (q *Queries) StitchDeleteDeleteStitchProjectAndOrphans3Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StitchDeleteDeleteStitchProjectAndOrphans3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StitchDeleteDeleteStitchProjectAndOrphans3(ctx, &params)
}

func (q *Queries) StitchDeleteOwnedClipIDsArgs(ctx context.Context, arg0 any, arg1 any) (out []string, err error) {
	var params StitchDeleteOwnedClipIDsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StitchDeleteOwnedClipIDs(ctx, &params)
}

func (q *Queries) StitchEditorRenderStitchJobCensorResultArgs(ctx context.Context, arg0 any) (out []byte, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StitchEditorRenderStitchJobCensorResult(ctx, param)
}

func (q *Queries) StitchFinishStitchReadyDeduplicatedArgs(ctx context.Context, arg0 any) (out *StitchFinishStitchReadyDeduplicatedRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StitchFinishStitchReadyDeduplicated(ctx, param)
}

func (q *Queries) StitchFinishStitchReadyDeduplicated2Args(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StitchFinishStitchReadyDeduplicated2(ctx, param)
}

func (q *Queries) StitchFinishStitchReadyDeduplicated3Args(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StitchFinishStitchReadyDeduplicated3(ctx, param)
}

func (q *Queries) StitchFinishStitchReadyDeduplicated4Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StitchFinishStitchReadyDeduplicated4Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StitchFinishStitchReadyDeduplicated4(ctx, &params)
}

func (q *Queries) StitchLibraryOwnedCountArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (out int64, err error) {
	var params StitchLibraryOwnedCountParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return out, err
	}
	return q.StitchLibraryOwnedCount(ctx, &params)
}

func (q *Queries) StitchLibrarySharedCountArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (out int64, err error) {
	var params StitchLibrarySharedCountParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return out, err
	}
	return q.StitchLibrarySharedCount(ctx, &params)
}

func (q *Queries) StorageDeleteVideoRow2Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.StorageDeleteVideoRow2(ctx, param)
}

func (q *Queries) StorageExecuteArgs(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StorageExecute(ctx, param)
}

func (q *Queries) StorageExecute2Args(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StorageExecute2(ctx, param)
}

func (q *Queries) StorageExecute3Args(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StorageExecute3(ctx, param)
}

func (q *Queries) StorageExecute4Args(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StorageExecute4(ctx, param)
}

func (q *Queries) StorageExecute5Args(ctx context.Context, arg0 any) (err error) {
	var param []pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.StorageExecute5(ctx, param)
}

func (q *Queries) StorageExecute6Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StorageExecute6Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StorageExecute6(ctx, &params)
}

func (q *Queries) StorageExecute7Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StorageExecute7Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StorageExecute7(ctx, &params)
}

func (q *Queries) StorageExecute8Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StorageExecute8Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StorageExecute8(ctx, &params)
}

func (q *Queries) StorageRestoreArgs(ctx context.Context, arg0 any) (out int64, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StorageRestore(ctx, param)
}

func (q *Queries) StorageRestore2Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.StorageRestore2(ctx, param)
}

func (q *Queries) StorageRestore3Args(ctx context.Context, arg0 any) (out pgtype.Timestamptz, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StorageRestore3(ctx, param)
}

func (q *Queries) StorageRestore4Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.StorageRestore4(ctx, param)
}

func (q *Queries) StorageRestore5Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StorageRestore5Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StorageRestore5(ctx, &params)
}

func (q *Queries) StorageRestore6Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.StorageRestore6(ctx, param)
}

func (q *Queries) StorageSetProtectedArgs(ctx context.Context, arg0 any, arg1 any) (n int64, err error) {
	var params StorageSetProtectedParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return 0, err
	}
	return q.StorageSetProtected(ctx, &params)
}

func (q *Queries) StorageSetProtected2Args(ctx context.Context, arg0 any, arg1 any) (n int64, err error) {
	var params StorageSetProtected2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return 0, err
	}
	return q.StorageSetProtected2(ctx, &params)
}

func (q *Queries) StoreAddCampaignMemberArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params StoreAddCampaignMemberParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.StoreAddCampaignMember(ctx, &params)
}

func (q *Queries) StoreCommentBatchHashForVideoArgs(ctx context.Context, arg0 any) (out *StoreCommentBatchHashForVideoRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreCommentBatchHashForVideo(ctx, param)
}

func (q *Queries) StoreCommitArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out *StoreCommitRow, err error) {
	var params StoreCommitParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.StoreCommit(ctx, &params)
}

func (q *Queries) StoreCommit2Args(ctx context.Context, arg0 any, arg1 any) (out *StoreCommit2Row, err error) {
	var params StoreCommit2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreCommit2(ctx, &params)
}

func (q *Queries) StoreCommit3Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any, arg8 any, arg9 any, arg10 any, arg11 any) (err error) {
	var params StoreCommit3Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7, arg8, arg9, arg10, arg11}); err != nil {
		return err
	}
	return q.StoreCommit3(ctx, &params)
}

func (q *Queries) StoreCommit5Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StoreCommit5Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StoreCommit5(ctx, &params)
}

func (q *Queries) StoreCommit7Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any, arg8 any, arg9 any, arg10 any, arg11 any, arg12 any, arg13 any) (out pgtype.UUID, err error) {
	var params StoreCommit7Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7, arg8, arg9, arg10, arg11, arg12, arg13}); err != nil {
		return out, err
	}
	return q.StoreCommit7(ctx, &params)
}

func (q *Queries) StoreCommit8Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any) (err error) {
	var params StoreCommit8Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5}); err != nil {
		return err
	}
	return q.StoreCommit8(ctx, &params)
}

func (q *Queries) StoreCommit9Args(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreCommit9(ctx, param)
}

func (q *Queries) StoreDryRunArgs(ctx context.Context, arg0 any, arg1 any) (out *StoreDryRunRow, err error) {
	var params StoreDryRunParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreDryRun(ctx, &params)
}

func (q *Queries) StoreEnableArgs(ctx context.Context, arg0 any, arg1 any) (out *StoreEnableRow, err error) {
	var params StoreEnableParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreEnable(ctx, &params)
}

func (q *Queries) StoreEnable2Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StoreEnable2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StoreEnable2(ctx, &params)
}

func (q *Queries) StoreEnable3Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params StoreEnable3Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.StoreEnable3(ctx, &params)
}

func (q *Queries) StoreEnable4Args(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreEnable4(ctx, param)
}

func (q *Queries) StoreFramePersonStyleArgs(ctx context.Context, arg0 any, arg1 any) (out []string, err error) {
	var params StoreFramePersonStyleParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreFramePersonStyle(ctx, &params)
}

func (q *Queries) StoreHistoryArgs(ctx context.Context, arg0 any, arg1 any) (out bool, err error) {
	var params StoreHistoryParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreHistory(ctx, &params)
}

func (q *Queries) StoreHistory2Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (out []*StoreHistory2Row, err error) {
	var params StoreHistory2Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.StoreHistory2(ctx, &params)
}

func (q *Queries) StoreHistoryMoveArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out *StoreHistoryMoveRow, err error) {
	var params StoreHistoryMoveParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.StoreHistoryMove(ctx, &params)
}

func (q *Queries) StoreHistoryMove2Args(ctx context.Context, arg0 any, arg1 any) (out *StoreHistoryMove2Row, err error) {
	var params StoreHistoryMove2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreHistoryMove2(ctx, &params)
}

func (q *Queries) StoreHistoryMove3Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any, arg8 any, arg9 any, arg10 any, arg11 any, arg12 any, arg13 any) (out pgtype.UUID, err error) {
	var params StoreHistoryMove3Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7, arg8, arg9, arg10, arg11, arg12, arg13}); err != nil {
		return out, err
	}
	return q.StoreHistoryMove3(ctx, &params)
}

func (q *Queries) StoreHistoryMove4Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any) (err error) {
	var params StoreHistoryMove4Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5}); err != nil {
		return err
	}
	return q.StoreHistoryMove4(ctx, &params)
}

func (q *Queries) StoreHistoryMove5Args(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreHistoryMove5(ctx, param)
}

func (q *Queries) StoreIndexBoundSlugsArgs(ctx context.Context, arg0 any, arg1 any) (out []string, err error) {
	var params StoreIndexBoundSlugsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreIndexBoundSlugs(ctx, &params)
}

func (q *Queries) StoreIndexEnsureWrittenTopicArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StoreIndexEnsureWrittenTopicParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StoreIndexEnsureWrittenTopic(ctx, &params)
}

func (q *Queries) StoreIndexIsTombstonedArgs(ctx context.Context, arg0 any, arg1 any) (out int32, err error) {
	var params StoreIndexIsTombstonedParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreIndexIsTombstoned(ctx, &params)
}

func (q *Queries) StoreIndexListTagsArgs(ctx context.Context, arg0 any, arg1 any) (out []*StoreIndexListTagsRow, err error) {
	var params StoreIndexListTagsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreIndexListTags(ctx, &params)
}

func (q *Queries) StoreIndexLoadTagArgs(ctx context.Context, arg0 any, arg1 any) (out *StoreIndexLoadTagRow, err error) {
	var params StoreIndexLoadTagParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreIndexLoadTag(ctx, &params)
}

func (q *Queries) StoreIndexLookupTombstoneArgs(ctx context.Context, arg0 any, arg1 any) (out *StoreIndexLookupTombstoneRow, err error) {
	var params StoreIndexLookupTombstoneParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreIndexLookupTombstone(ctx, &params)
}

func (q *Queries) StoreIndexPageStatusArgs(ctx context.Context, arg0 any, arg1 any) (out string, err error) {
	var params StoreIndexPageStatusParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreIndexPageStatus(ctx, &params)
}

func (q *Queries) StoreIndexPromoteReadyArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out []*StoreIndexPromoteReadyRow, err error) {
	var params StoreIndexPromoteReadyParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.StoreIndexPromoteReady(ctx, &params)
}

func (q *Queries) StoreIndexTombstoneArchived2Args(ctx context.Context, arg0 any) (err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return err
	}
	return q.StoreIndexTombstoneArchived2(ctx, param)
}

func (q *Queries) StoreIndexTouchTagArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params StoreIndexTouchTagParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.StoreIndexTouchTag(ctx, &params)
}

func (q *Queries) StoreIndexWriteTombstoneArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params StoreIndexWriteTombstoneParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.StoreIndexWriteTombstone(ctx, &params)
}

func (q *Queries) StoreInsertRaidCampaignArgs(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param *int64
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreInsertRaidCampaign(ctx, param)
}

func (q *Queries) StoreInsertRaidCampaign2Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any) (err error) {
	var params StoreInsertRaidCampaign2Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6}); err != nil {
		return err
	}
	return q.StoreInsertRaidCampaign2(ctx, &params)
}

func (q *Queries) StoreInsertRaidCampaign3Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any) (out pgtype.UUID, err error) {
	var params StoreInsertRaidCampaign3Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6}); err != nil {
		return out, err
	}
	return q.StoreInsertRaidCampaign3(ctx, &params)
}

func (q *Queries) StoreLinkShowArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params StoreLinkShowParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.StoreLinkShow(ctx, &params)
}

func (q *Queries) StoreListContextWindowsForSpeechToneArgs(ctx context.Context, arg0 any) (out []*StoreListContextWindowsForSpeechToneRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreListContextWindowsForSpeechTone(ctx, param)
}

func (q *Queries) StoreListUnscoredCommentsForVideoArgs(ctx context.Context, arg0 any, arg1 any) (out []*StoreListUnscoredCommentsForVideoRow, err error) {
	var params StoreListUnscoredCommentsForVideoParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreListUnscoredCommentsForVideo(ctx, &params)
}

func (q *Queries) StoreListVideosNeedingCommentClassifyArgs(ctx context.Context, arg0 any, arg1 any) (out []pgtype.UUID, err error) {
	var params StoreListVideosNeedingCommentClassifyParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreListVideosNeedingCommentClassify(ctx, &params)
}

func (q *Queries) StoreListVideosNeedingSpeechToneArgs(ctx context.Context, arg0 any, arg1 any) (out []pgtype.UUID, err error) {
	var params StoreListVideosNeedingSpeechToneParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreListVideosNeedingSpeechTone(ctx, &params)
}

func (q *Queries) StoreLoadFaceBoxArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out *StoreLoadFaceBoxRow, err error) {
	var params StoreLoadFaceBoxParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.StoreLoadFaceBox(ctx, &params)
}

func (q *Queries) StoreLoadFacesNearArgs(ctx context.Context, arg0 any, arg1 any) (out []*StoreLoadFacesNearRow, err error) {
	var params StoreLoadFacesNearParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreLoadFacesNear(ctx, &params)
}

func (q *Queries) StoreLoadPersonStyleArgs(ctx context.Context, arg0 any) (out []byte, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreLoadPersonStyle(ctx, param)
}

func (q *Queries) StoreLoadProjectStyleArgs(ctx context.Context, arg0 any, arg1 any) (out []byte, err error) {
	var params StoreLoadProjectStyleParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreLoadProjectStyle(ctx, &params)
}

func (q *Queries) StoreLoadShowStyleArgs(ctx context.Context, arg0 any) (out []byte, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreLoadShowStyle(ctx, param)
}

func (q *Queries) StoreLoadVideoFileArgs(ctx context.Context, arg0 any) (out *StoreLoadVideoFileRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreLoadVideoFile(ctx, param)
}

func (q *Queries) StoreMergeArgs(ctx context.Context, arg0 any, arg1 any) (out string, err error) {
	var params StoreMergeParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreMerge(ctx, &params)
}

func (q *Queries) StoreMergeWriteArgs(ctx context.Context, arg0 any, arg1 any) (out []string, err error) {
	var params StoreMergeWriteParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreMergeWrite(ctx, &params)
}

func (q *Queries) StoreMergeWrite2Args(ctx context.Context, arg0 any, arg1 any) (out string, err error) {
	var params StoreMergeWrite2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreMergeWrite2(ctx, &params)
}

func (q *Queries) StoreMergeWrite3Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (out string, err error) {
	var params StoreMergeWrite3Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.StoreMergeWrite3(ctx, &params)
}

func (q *Queries) StoreMergeWrite4Args(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreMergeWrite4(ctx, param)
}

func (q *Queries) StoreMergeWrite5Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params StoreMergeWrite5Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.StoreMergeWrite5(ctx, &params)
}

func (q *Queries) StoreMergeWrite6Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params StoreMergeWrite6Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.StoreMergeWrite6(ctx, &params)
}

func (q *Queries) StoreProjectRevisionArgs(ctx context.Context, arg0 any, arg1 any) (out int64, err error) {
	var params StoreProjectRevisionParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreProjectRevision(ctx, &params)
}

func (q *Queries) StorePutArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any) (err error) {
	var params StorePutParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7}); err != nil {
		return err
	}
	return q.StorePut(ctx, &params)
}

func (q *Queries) StoreRequirePersonAndShowArgs(ctx context.Context, arg0 any, arg1 any) (out *StoreRequirePersonAndShowRow, err error) {
	var params StoreRequirePersonAndShowParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreRequirePersonAndShow(ctx, &params)
}

func (q *Queries) StoreResolveDiscardClipSegmentsArgs(ctx context.Context, arg0 any) (out pgtype.UUID, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreResolveDiscardClipSegments(ctx, param)
}

func (q *Queries) StoreSetThumbnailPathArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out int64, err error) {
	var params StoreSetThumbnailPathParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.StoreSetThumbnailPath(ctx, &params)
}

func (q *Queries) StoreSourcesValidateNestedRenderJobArgs(ctx context.Context, arg0 any) (out *StoreSourcesValidateNestedRenderJobRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreSourcesValidateNestedRenderJob(ctx, param)
}

func (q *Queries) StoreSourcesValidateSourcesWithExistingExportsArgs(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreSourcesValidateSourcesWithExistingExports(ctx, param)
}

func (q *Queries) StoreSourcesValidateSourcesWithExistingExports2Args(ctx context.Context, arg0 any, arg1 any) (out *int32, err error) {
	var params StoreSourcesValidateSourcesWithExistingExports2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreSourcesValidateSourcesWithExistingExports2(ctx, &params)
}

func (q *Queries) StoreSourcesValidateSourcesWithExistingExports3Args(ctx context.Context, arg0 any) (out *StoreSourcesValidateSourcesWithExistingExports3Row, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StoreSourcesValidateSourcesWithExistingExports3(ctx, param)
}

func (q *Queries) StoreUnlinkShowArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params StoreUnlinkShowParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.StoreUnlinkShow(ctx, &params)
}

func (q *Queries) StoreUpdateCommentSimhashArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params StoreUpdateCommentSimhashParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.StoreUpdateCommentSimhash(ctx, &params)
}

func (q *Queries) StoreUpdateCommenterStyleArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params StoreUpdateCommenterStyleParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.StoreUpdateCommenterStyle(ctx, &params)
}

func (q *Queries) StoreUpdateCommenterStyle2Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params StoreUpdateCommenterStyle2Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.StoreUpdateCommenterStyle2(ctx, &params)
}

func (q *Queries) StoreUpsertCampaignArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any, arg8 any) (out pgtype.UUID, err error) {
	var params StoreUpsertCampaignParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7, arg8}); err != nil {
		return out, err
	}
	return q.StoreUpsertCampaign(ctx, &params)
}

func (q *Queries) StoreUpsertCampaign2Args(ctx context.Context, arg0 any, arg1 any) (out pgtype.UUID, err error) {
	var params StoreUpsertCampaign2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreUpsertCampaign2(ctx, &params)
}

func (q *Queries) StoreUpsertCampaign3Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any) (err error) {
	var params StoreUpsertCampaign3Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7}); err != nil {
		return err
	}
	return q.StoreUpsertCampaign3(ctx, &params)
}

func (q *Queries) StoreUpsertCampaign4Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any, arg8 any) (out pgtype.UUID, err error) {
	var params StoreUpsertCampaign4Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7, arg8}); err != nil {
		return out, err
	}
	return q.StoreUpsertCampaign4(ctx, &params)
}

func (q *Queries) StoreUpsertCommentScoreArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (err error) {
	var params StoreUpsertCommentScoreParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return err
	}
	return q.StoreUpsertCommentScore(ctx, &params)
}

func (q *Queries) StoreUpsertCommentedByEdgeArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (err error) {
	var params StoreUpsertCommentedByEdgeParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return err
	}
	return q.StoreUpsertCommentedByEdge(ctx, &params)
}

func (q *Queries) StoreUpsertFlagArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any) (err error) {
	var params StoreUpsertFlagParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6}); err != nil {
		return err
	}
	return q.StoreUpsertFlag(ctx, &params)
}

func (q *Queries) StoreUpsertFlag2Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any) (err error) {
	var params StoreUpsertFlag2Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6}); err != nil {
		return err
	}
	return q.StoreUpsertFlag2(ctx, &params)
}

func (q *Queries) StoreUpsertSpeechScoreArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any) (err error) {
	var params StoreUpsertSpeechScoreParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7}); err != nil {
		return err
	}
	return q.StoreUpsertSpeechScore(ctx, &params)
}

func (q *Queries) StoreUpsertStyleLink2Args(ctx context.Context, arg0 any, arg1 any) (out int32, err error) {
	var params StoreUpsertStyleLink2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.StoreUpsertStyleLink2(ctx, &params)
}

func (q *Queries) StoreUpsertStyleLink3Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params StoreUpsertStyleLink3Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.StoreUpsertStyleLink3(ctx, &params)
}

func (q *Queries) StoreUpsertStyleLink4Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params StoreUpsertStyleLink4Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.StoreUpsertStyleLink4(ctx, &params)
}

func (q *Queries) StreamStitchRenderKindArgs(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.StreamStitchRenderKind(ctx, param)
}

func (q *Queries) TeaserCaptionPresetsDeleteCaptionPresetArgs(ctx context.Context, arg0 any, arg1 any) (out *TeaserCaptionPresetsDeleteCaptionPresetRow, err error) {
	var params TeaserCaptionPresetsDeleteCaptionPresetParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.TeaserCaptionPresetsDeleteCaptionPreset(ctx, &params)
}

func (q *Queries) TeaserCaptionPresetsDeleteCaptionPreset2Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (out int64, err error) {
	var params TeaserCaptionPresetsDeleteCaptionPreset2Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.TeaserCaptionPresetsDeleteCaptionPreset2(ctx, &params)
}

func (q *Queries) TeaserCaptionPresetsListCaptionPresetsArgs(ctx context.Context, arg0 any, arg1 any) (out []*TeaserCaptionPresetsListCaptionPresetsRow, err error) {
	var params TeaserCaptionPresetsListCaptionPresetsParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.TeaserCaptionPresetsListCaptionPresets(ctx, &params)
}

func (q *Queries) TeaserCaptionPresetsSaveCaptionPresetArgs(ctx context.Context, arg0 any, arg1 any) (out *TeaserCaptionPresetsSaveCaptionPresetRow, err error) {
	var params TeaserCaptionPresetsSaveCaptionPresetParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.TeaserCaptionPresetsSaveCaptionPreset(ctx, &params)
}

func (q *Queries) TeaserCaptionPresetsSaveCaptionPreset2Args(ctx context.Context, arg0 any, arg1 any, arg2 any) (out *TeaserCaptionPresetsSaveCaptionPreset2Row, err error) {
	var params TeaserCaptionPresetsSaveCaptionPreset2Params
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.TeaserCaptionPresetsSaveCaptionPreset2(ctx, &params)
}

func (q *Queries) TeaserCaptionPresetsSaveCaptionPreset3Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (out bool, err error) {
	var params TeaserCaptionPresetsSaveCaptionPreset3Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return out, err
	}
	return q.TeaserCaptionPresetsSaveCaptionPreset3(ctx, &params)
}

func (q *Queries) TeaserCaptionPresetsSaveCaptionPreset4Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any) (out *TeaserCaptionPresetsSaveCaptionPreset4Row, err error) {
	var params TeaserCaptionPresetsSaveCaptionPreset4Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5}); err != nil {
		return out, err
	}
	return q.TeaserCaptionPresetsSaveCaptionPreset4(ctx, &params)
}

func (q *Queries) TeaserCaptionPresetsSaveCaptionPreset5Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (out *TeaserCaptionPresetsSaveCaptionPreset5Row, err error) {
	var params TeaserCaptionPresetsSaveCaptionPreset5Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return out, err
	}
	return q.TeaserCaptionPresetsSaveCaptionPreset5(ctx, &params)
}

func (q *Queries) TeaserCheckTeaserArgs(ctx context.Context, arg0 any) (out []*TeaserCheckTeaserRow, err error) {
	var param []pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.TeaserCheckTeaser(ctx, param)
}

func (q *Queries) TeaserCheckTeaser2Args(ctx context.Context, arg0 any, arg1 any) (out []byte, err error) {
	var params TeaserCheckTeaser2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.TeaserCheckTeaser2(ctx, &params)
}

func (q *Queries) TeaserScopeOnlyTeasersArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any) (out []*TeaserScopeOnlyTeasersRow, err error) {
	var params TeaserScopeOnlyTeasersParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5}); err != nil {
		return out, err
	}
	return q.TeaserScopeOnlyTeasers(ctx, &params)
}

func (q *Queries) TeaserStoreCreateTeaserArgs(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.TeaserStoreCreateTeaser(ctx, param)
}

func (q *Queries) TeaserStoreCreateTeaser2Args(ctx context.Context, arg0 any) (out *TeaserStoreCreateTeaser2Row, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.TeaserStoreCreateTeaser2(ctx, param)
}

func (q *Queries) TeaserStoreCreateTeaser3Args(ctx context.Context, arg0 any, arg1 any) (out *TeaserStoreCreateTeaser3Row, err error) {
	var params TeaserStoreCreateTeaser3Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.TeaserStoreCreateTeaser3(ctx, &params)
}

func (q *Queries) TeaserStoreCreateTeaser4Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params TeaserStoreCreateTeaser4Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.TeaserStoreCreateTeaser4(ctx, &params)
}

func (q *Queries) TeaserStoreCreateTeaser5Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any, arg8 any, arg9 any) (out pgtype.UUID, err error) {
	var params TeaserStoreCreateTeaser5Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7, arg8, arg9}); err != nil {
		return out, err
	}
	return q.TeaserStoreCreateTeaser5(ctx, &params)
}

func (q *Queries) TeaserStoreCreateTeaser6Args(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params TeaserStoreCreateTeaser6Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.TeaserStoreCreateTeaser6(ctx, &params)
}

func (q *Queries) TeaserStoreValidateTeaserSourcesArgs(ctx context.Context, arg0 any) (out *int32, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.TeaserStoreValidateTeaserSources(ctx, param)
}

func (q *Queries) ThumbnailBuildEditorArgs(ctx context.Context, arg0 any, arg1 any) (out pgtype.UUID, err error) {
	var params ThumbnailBuildEditorParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ThumbnailBuildEditor(ctx, &params)
}

func (q *Queries) ThumbnailRepairProjectPublishThumbnailArgs(ctx context.Context, arg0 any, arg1 any) (out *ThumbnailRepairProjectPublishThumbnailRow, err error) {
	var params ThumbnailRepairProjectPublishThumbnailParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.ThumbnailRepairProjectPublishThumbnail(ctx, &params)
}

func (q *Queries) ThumbnailRepairRepairThumbnailArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params ThumbnailRepairRepairThumbnailParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.ThumbnailRepairRepairThumbnail(ctx, &params)
}

func (q *Queries) TokenPrepare2Args(ctx context.Context, arg0 any) (out string, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.TokenPrepare2(ctx, param)
}

func (q *Queries) TombstoneRetiredAliasesArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params TombstoneRetiredAliasesParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.TombstoneRetiredAliases(ctx, &params)
}

func (q *Queries) TombstoneRetiredSlugsArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (err error) {
	var params TombstoneRetiredSlugsParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return err
	}
	return q.TombstoneRetiredSlugs(ctx, &params)
}

func (q *Queries) TranscriptCountArgs(ctx context.Context, arg0 any) (out *TranscriptCountRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.TranscriptCount(ctx, param)
}

func (q *Queries) TranscriptQualityQueryTranscriptQualityArgs(ctx context.Context, arg0 any) (out []*TranscriptQualityQueryTranscriptQualityRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.TranscriptQualityQueryTranscriptQuality(ctx, param)
}

func (q *Queries) UnnamedFacePairArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out *UnnamedFacePairRow, err error) {
	var params UnnamedFacePairParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.UnnamedFacePair(ctx, &params)
}

func (q *Queries) UnnamedFacesReconcileUnnamedFacesArgs(ctx context.Context, arg0 any, arg1 any, arg2 any) (out pgtype.UUID, err error) {
	var params UnnamedFacesReconcileUnnamedFacesParams
	if err = setFields(&params, []any{arg0, arg1, arg2}); err != nil {
		return out, err
	}
	return q.UnnamedFacesReconcileUnnamedFaces(ctx, &params)
}

func (q *Queries) UnnamedFacesReconcileUnnamedFaces2Args(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params UnnamedFacesReconcileUnnamedFaces2Params
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.UnnamedFacesReconcileUnnamedFaces2(ctx, &params)
}

func (q *Queries) UpsertAnalyzerArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any, arg6 any, arg7 any, arg8 any, arg9 any, arg10 any, arg11 any, arg12 any, arg13 any, arg14 any, arg15 any) (err error) {
	var params UpsertAnalyzerParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5, arg6, arg7, arg8, arg9, arg10, arg11, arg12, arg13, arg14, arg15}); err != nil {
		return err
	}
	return q.UpsertAnalyzer(ctx, &params)
}

func (q *Queries) UpsertRuntimeDownArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (err error) {
	var params UpsertRuntimeDownParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return err
	}
	return q.UpsertRuntimeDown(ctx, &params)
}

func (q *Queries) UpsertRuntimeUpArgs(ctx context.Context, arg0 any, arg1 any) (err error) {
	var params UpsertRuntimeUpParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return err
	}
	return q.UpsertRuntimeUp(ctx, &params)
}

func (q *Queries) UpsertWeekArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any) (err error) {
	var params UpsertWeekParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5}); err != nil {
		return err
	}
	return q.UpsertWeek(ctx, &params)
}

func (q *Queries) VideoPeopleHandleVideoFaceNameArgs(ctx context.Context, arg0 any) (out []*VideoPeopleHandleVideoFaceNameRow, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.VideoPeopleHandleVideoFaceName(ctx, param)
}

func (q *Queries) VideoPeopleHandleVideoFaceName2Args(ctx context.Context, arg0 any, arg1 any) (out bool, err error) {
	var params VideoPeopleHandleVideoFaceName2Params
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.VideoPeopleHandleVideoFaceName2(ctx, &params)
}

func (q *Queries) VideoShowLoadShowMatesArgs(ctx context.Context, arg0 any) (out []interface{}, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.VideoShowLoadShowMates(ctx, param)
}

func (q *Queries) VideoShowLoadVideoShowArgs(ctx context.Context, arg0 any) (out *VideoShowLoadVideoShowRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.VideoShowLoadVideoShow(ctx, param)
}

func (q *Queries) VideoShowLoadVideoShowIDsArgs(ctx context.Context, arg0 any) (out *VideoShowLoadVideoShowIDsRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.VideoShowLoadVideoShowIDs(ctx, param)
}

func (q *Queries) VisionEnqueueSelectedFaceIndexesArgs(ctx context.Context, arg0 any) (out *VisionEnqueueSelectedFaceIndexesRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.VisionEnqueueSelectedFaceIndexes(ctx, param)
}

func (q *Queries) VoiceCampaignPlanVoiceCampaignArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any) (out bool, err error) {
	var params VoiceCampaignPlanVoiceCampaignParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4}); err != nil {
		return out, err
	}
	return q.VoiceCampaignPlanVoiceCampaign(ctx, &params)
}

func (q *Queries) VoiceCampaignVoiceCampaignGalleryArgs(ctx context.Context, arg0 any) (out *VoiceCampaignVoiceCampaignGalleryRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.VoiceCampaignVoiceCampaignGallery(ctx, param)
}

func (q *Queries) VoiceprintDbLookupPersonArgs(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.VoiceprintDbLookupPerson(ctx, param)
}

func (q *Queries) VoiceprintDbLookupPerson2Args(ctx context.Context, arg0 any) (out bool, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.VoiceprintDbLookupPerson2(ctx, param)
}

func (q *Queries) VoiceprintDbProfileVideosArgs(ctx context.Context, arg0 any, arg1 any) (out string, err error) {
	var params VoiceprintDbProfileVideosParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.VoiceprintDbProfileVideos(ctx, &params)
}

func (q *Queries) VoiceprintDbProfileVideos2Args(ctx context.Context, arg0 any) (out []string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.VoiceprintDbProfileVideos2(ctx, param)
}

func (q *Queries) VoiceprintDbSpeakerScoresArgs(ctx context.Context, arg0 any) (out []*VoiceprintDbSpeakerScoresRow, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.VoiceprintDbSpeakerScores(ctx, param)
}

func (q *Queries) WatchWatchCaptureArgs(ctx context.Context, arg0 any) (out string, err error) {
	var param pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.WatchWatchCapture(ctx, param)
}

func (q *Queries) WebhooksRequireWebhookDeliveryArgs(ctx context.Context, arg0 any, arg1 any) (out int32, err error) {
	var params WebhooksRequireWebhookDeliveryParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.WebhooksRequireWebhookDelivery(ctx, &params)
}

func (q *Queries) WindowsForVideosArgs(ctx context.Context, arg0 any) (out []*WindowsForVideosRow, err error) {
	var param []pgtype.UUID
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.WindowsForVideos(ctx, param)
}

func (q *Queries) YoutubeManagementAuthorizeYouTubeVideoVisibilityArgs(ctx context.Context, arg0 any, arg1 any) (out bool, err error) {
	var params YoutubeManagementAuthorizeYouTubeVideoVisibilityParams
	if err = setFields(&params, []any{arg0, arg1}); err != nil {
		return out, err
	}
	return q.YoutubeManagementAuthorizeYouTubeVideoVisibility(ctx, &params)
}

func (q *Queries) YoutubeSetYouTubeArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any) (out int64, err error) {
	var params YoutubeSetYouTubeParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3}); err != nil {
		return out, err
	}
	return q.YoutubeSetYouTube(ctx, &params)
}

func (q *Queries) YoutubeSetYouTube2Args(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.YoutubeSetYouTube2(ctx, param)
}

func (q *Queries) YoutubeSetYouTubePackagingArgs(ctx context.Context, arg0 any, arg1 any, arg2 any, arg3 any, arg4 any, arg5 any) (out int64, err error) {
	var params YoutubeSetYouTubePackagingParams
	if err = setFields(&params, []any{arg0, arg1, arg2, arg3, arg4, arg5}); err != nil {
		return out, err
	}
	return q.YoutubeSetYouTubePackaging(ctx, &params)
}

func (q *Queries) YoutubeSetYouTubePackaging2Args(ctx context.Context, arg0 any) (out interface{}, err error) {
	var param string
	if err = setValue(reflect.ValueOf(&param).Elem(), arg0); err != nil {
		return out, err
	}
	return q.YoutubeSetYouTubePackaging2(ctx, param)
}
