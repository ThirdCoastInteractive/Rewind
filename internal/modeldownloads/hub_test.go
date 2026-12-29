package modeldownloads

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// REWIND_TEST_GGUF_HUB=1 opts into public metadata and a tiny single-file
// download. Never download the full Qwen checkpoints in routine CI.
func TestPublicHub(t *testing.T) {
	if os.Getenv("REWIND_TEST_GGUF_HUB") != "1" {
		t.Skip("set REWIND_TEST_GGUF_HUB=1 to contact Hugging Face")
	}
	m := localStore(t)
	for quant, first := range map[string]int64{
		"UD-IQ3_XXS": 17214963808, "UD-IQ4_XS": 20516282464, "UD-Q3_K_XL": 19360743520, "UD-Q4_K_M": 23664328800, "UD-Q4_K_XL": 24719106144,
	} {
		t.Run(quant, func(t *testing.T) {
			plan := action(t, m, Request{Action: "plan", Model: "gguf:qwen4", Repo: "unsloth/Qwen4-35B-A3B-GGUF", Quant: quant, Engram: true, Revision: "3260a77d6f04ad2a5b227b1915b6a1d148140fad", Projector: "mmproj-BF16.gguf"}).Plan
			require.Equal(t, "apache-2.0", plan.License)
			require.Len(t, plan.Files, 3)
			require.Equal(t, first, plan.Files[0].Size)
			require.EqualValues(t, 11520258240, plan.Files[1].Size)
			require.EqualValues(t, 902822144, plan.Files[2].Size)
			require.True(t, plan.Files[2].Projector)
		})
	}
	t.Run("TinyGGUF", func(t *testing.T) {
		req := Request{Action: "plan", Model: "gguf:tiny-stories", Repo: "ggml-org/models", Revision: "499bc8821c6b12b4e53c5bffcb21ec206f212d81", Quant: "stories260K"}
		plan := action(t, m, req).Plan
		require.Len(t, plan.Files, 1)
		require.EqualValues(t, 1185376, plan.TotalBytes)
		require.Equal(t, "tinyllamas/stories260K.gguf", plan.Files[0].Name)
		req.Action = "install"
		req.AcceptLicense = true
		req.OperationKey = "test-tiny"
		j := action(t, m, req).Download
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		stop := launch(m)
		defer stop()
		var done *Job
		for ctx.Err() == nil {
			done = action(t, m, Request{Action: "list", ID: j.ID}).Download
			if done.Status == "complete" || done.Status == "failed" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		require.NoError(t, ctx.Err())
		require.Empty(t, done.Error)
		require.Len(t, m.installed(), 1)
		data, err := os.ReadFile(m.installed()[0].ModelPath)
		require.NoError(t, err)
		require.Equal(t, plan.Files[0].Hash, sum(data))
	})
}
