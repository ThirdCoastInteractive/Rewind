package plugin

// MLWorkflow describes a stored job kind. Historical rows remain identifiable
// even when a workflow is hidden in the console or has no claiming worker.
type MLWorkflow struct {
	Kind, Label, DetailLabel string
	Hidden, NoWorker         bool
}

// MLWorkflows follows worker startup order. A new workflow gets a worker
// queue, a processing filter and an entry in the agent tool description.
var MLWorkflows = []MLWorkflow{
	{Kind: KindTranscribe, Label: "Captions"},
	{Kind: KindAlignWords, Label: "Word alignment"},
	{Kind: KindContext, Label: "Context"},
	{Kind: KindRefine, Label: "Boundaries"},
	{Kind: KindDiarize, Label: "Speakers"},
	{Kind: KindClipJudgment, Label: "Clip judgment"},
	{Kind: KindClassify, Label: "Comment tone", Hidden: true},
	{Kind: KindSpeechTone, Label: "Speech tone"},
	{Kind: KindAudioEvents, Label: "Sound events", DetailLabel: "Audio events"},
	{Kind: KindVoiceMatch, Label: "Voice match", DetailLabel: "Voice matching"},
	{Kind: KindFaceIndex, Label: "Faces", DetailLabel: "Face index"},
	{Kind: KindImageGen, Label: "Image generation"},
	{Kind: KindEmbed, Label: "Visual index", Hidden: true, NoWorker: true},
}

func LookupMLWorkflow(kind string) (MLWorkflow, bool) {
	for _, workflow := range MLWorkflows {
		if workflow.Kind == kind {
			return workflow, true
		}
	}
	return MLWorkflow{}, false
}
