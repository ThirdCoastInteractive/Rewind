# Models & processing

Open **Models & processing** at `/models` in your self-hosted Rewind installation. An administrator can change defaults for the installation. You can edit, review and publish manually without downloading a model.

## Choose a model

The picker shows **Editing assistant** and **Transcription**. Each has a **Current** label for the saved choice. Open the list to see the recommendation, installed models and other downloads. Select **Scan hardware** to check again while your normal apps are running.

1. Pick a model. To try Qwen4, look under **Editing assistant** for **Qwen4 35B A3B · UD-IQ4_XS**. The picker shows only choices compatible with the task and excludes models known to be unsupported.
2. If you see **Download**, check the size, source and license, then confirm. The progress link opens **Downloads**. You can close the browser while the worker runs.
3. Choose **Test** if prompted. After a successful test, choose **Use model** and confirm with **Apply change**. New work uses that choice. Existing runs keep their models.

**Advanced** opens the full controls. Use **Installed** to set a different model for an individual task such as episode context or clip judgment. Use **Performance → Editorial skills** to compare how models handle a story and a revision request. **Browse** includes the full catalog and compatibility details. **Downloads** lets you manage transfers.

Selecting, downloading and testing leave your current defaults in place. No model change starts clipping or publishes an edit.

## Choose a Qwen4 download

Rewind runs the [Unsloth Qwen4 35B A3B GGUF](https://huggingface.co/unsloth/Qwen4-35B-A3B-GGUF) variants with llama.cpp inside `rewind-ml`. Each built-in choice includes two numbered files and a vision projector. The [official FP8 checkpoint](https://huggingface.co/Qwen/Qwen4-35B-A3B-FP8) needs a separate compatible inference server. The local GGUF importer cannot load FP8 safetensors.

The catalog pins [revision 3260a77](https://huggingface.co/unsloth/Qwen4-35B-A3B-GGUF/tree/3260a77d6f04ad2a5b227b1915b6a1d148140fad), licensed under Apache-2.0. These totals include the 11,520,258,240-byte Engram shard and 902,822,144-byte `mmproj-BF16.gguf`. They describe the initial download with an empty cache.

| Variant | Total bytes | Approximate space | When to try it |
| --- | ---: | ---: | --- |
| UD-Q3_K_XL | 31,783,823,904 | 29.6 GiB | Smallest of the four catalog entries |
| UD-IQ4_XS | 32,939,362,848 | 30.7 GiB | Starting point for the Balanced setting |
| UD-Q4_K_M | 36,087,409,184 | 33.6 GiB | Compare a larger quantization on your own editing tasks |
| UD-Q4_K_XL | 37,142,186,528 | 34.6 GiB | Largest option when the worker has room |

A quantization changes how the model weights are stored. Larger files can preserve more information. Compare the actual responses and speed on your machine before committing to one. The catalog's quality ranking guides recommendations. A benchmark measures your installation.

## Read the hardware scan

- **Disk** is the storage available to the worker. Keep room for recordings and exports. The GGUF worker reserves at least 256 MiB and reuses matching SHA-256 files when possible. Filesystems without hard-link or symlink support may require a second copy. Keep local imports until the job finishes.
- **RAM** is limited by what Docker gives the worker. **VRAM** is the memory the worker can see on a supported GPU. A host GPU can be invisible to Docker. Check the runtime and acceleration report before assuming a model will use it.
- **Likely to fit** is an estimate. **Needs offloading** means some of the work will use system memory. **Resources in use** can change after recording, rendering or closing other programs. **Compatibility unknown** can appear for remote runtimes. **Incompatible** includes insufficient memory and missing runtime support.
- The Qwen4 Engram shard uses memory-mapped storage. A fast local SSD helps. The download total alone cannot predict GPU memory requirements. Context length, cache format, GPU offload and other workloads all affect memory use.
- If the worker cannot load Qwen4, check the reported reason. Update the ML image if llama.cpp lacks the required Engram or vision support. If memory is tight, release an idle model, shorten context, or choose a smaller model. Scan again and retest after hardware or runtime changes. When a local weight file is available, a scan samples 16 MiB of sequential reads. A slow sample lowers the ranking of large models in Balanced mode. Filesystem caching and Docker mounts can change the result, so compare actual startup times in Performance.

## Compare results and adjust processing

In **Performance**, choose one model, optionally another under **Compare with**, then **Start test**. Compare under similar loads. Compatibility tests exercise real inference and check structured tool calls and tool-result recall for assistant models. Performance results can include first-response time, tokens per second and sampled memory use. Peak memory includes other work on the worker. Missing measurements mean the runtime did not report them.

The **Editorial skills** test uses a built-in timeline. You may also select one of your episodes for a transcript quotation check on a local model. This test leaves the episode and projects unchanged. The external provider option only accepts synthetic tests with consent.

To check real output, use **Advanced → Try an editorial task**. Ask a tested local model to suggest titles from a transcript excerpt, assess a candidate or review a thumbnail. For thumbnail evaluation, attach a JPEG, PNG or WebP image up to 1.3 MB. Rewind keeps the response in activity history and leaves the project unchanged.

Under **Advanced**, choose your tasks and processing goal. **Balanced** considers fit and quality. **Fast processing** and **Keep this computer responsive** favor smaller, faster choices. **Minimize downloads** favors installed models. **Manual editing only** turns off model suggestions.

Choose when automatic work should run and whose work takes priority. For overnight work, select local hours and an IANA time zone such as `America/Chicago`. **Only on request** pauses automatic processing. Explicit jobs can still run. A GGUF download can also have its own scheduled start and speed limit. A limit of 0 Mbps means unlimited.

Advanced inference settings include context length, GPU memory reserve, layers on GPU (−1 for automatic, 0 for CPU), CPU mixture-of-experts layers, flash attention and cache precision. Start with the defaults. Reduce context before trying a lower-precision cache. Quantized cache modes need compatible flash attention. Test again after changing inference settings. Optional fallback lets supported local editorial tasks use a compatible, tested assistant when their selected model is unavailable.

## Manage downloads and restore a model

Use **Downloads** to pause, resume, retry or cancel a transfer. GGUF downloads keep their pinned revision and partial data across restarts. If the host cannot resume a file, Rewind starts that file again and checks its size and SHA-256 before activating it. The worker verifies every numbered shard. A failed replacement leaves the previous installation available.

| Situation | Action |
| --- | --- |
| Missing or damaged GGUF file | Choose **Repair**. Rewind checks the cached files and obtains missing bytes from the pinned source. For imports, put the original files back in the same import folder. |
| Access denied | Confirm repository access and any required license agreement on Hugging Face. Configure a read token on the worker if needed, then retry. |
| Out of space | Free space on the drive holding the model volume, then resume. Cancelling a transfer releases unneeded partial files. |
| New version performs worse | In **Advanced**, choose **Restore** for a retained revision. Retest before using it. |
| Model is in use | Wait for the run to finish. Reassign every task using it before removing it. Unloading an idle model releases memory while preserving its files. |

**Remove** deletes the selected GGUF installation and its retained revisions. Files still referenced by other installations remain. The original files in your import folder, recordings and projects stay in place.

## Add your own model

Open **Advanced → Add a custom model**. Pick a unique local name. Use files and model repositories you trust. A correct checksum confirms the transferred bytes match the source. It cannot evaluate the model's behavior.

- **Hugging Face GGUF** takes a repository such as `publisher/repository`, the exact quantization label, and optionally a commit hash and matching vision projector filename. Use the Engram setting only for compatible split models. Review the resolved revision before installing.
- **Local GGUF** reads from `bin/models/gguf/import` inside your Rewind installation, mounted as `/models/gguf/import` on the worker. Put a single file there and enter its filename, or put one complete shard set in a subfolder and enter the subfolder name. Keep the original numbered filenames together. Include the matching projector in the same folder and enter its filename for vision. The preview checks headers and estimates space. The worker hashes the import before copying and verifies the copy again.
- **Ollama tag** uses a tag available to your configured Ollama server.

Choose **Review model**, confirm the source and license, then install, test and assign it. Avoid entering passwords, access tokens or signed links in model names and repository fields.

## Optional operator settings

The stock Compose configuration already mounts these folders. Set the indicated paths in your private installation environment, then recreate the affected services with `docker compose up -d` from the installation directory. Use the launcher-generated environment file if your installation uses one. Restrict access to the files and keep them out of Git, shared backups, screenshots and chat.

### Private downloads

Save a Hugging Face read token in `bin/model-secrets/hf-token` and set `REWIND_HF_TOKEN_FILE=/etc/rewind/model-secrets/hf-token`. The file setting takes precedence over `REWIND_HF_TOKEN`. Prefer the file because environment values may be visible through container inspection. This token is for downloading weights. Rewind does not send recordings to Hugging Face to fetch a model.

### Local catalog

Save a JSON file as `bin/model-catalog/models.json` and set `REWIND_MODEL_CATALOG_FILE=/etc/rewind/model-catalog/models.json`. The following optional entry adds a smaller variant from the same pinned repository.

```json
{
  "version": 1,
  "models": [
    {
      "id": "gguf:studio-qwen4-iq3",
      "name": "Studio Qwen4 35B A3B",
      "description": "Smaller quantization for local comparisons",
      "repo": "unsloth/Qwen4-35B-A3B-GGUF",
      "variant": "UD-IQ3_XXS",
      "pin": "3260a77d6f04ad2a5b227b1915b6a1d148140fad",
      "projector": "mmproj-BF16.gguf",
      "engram": true,
      "license": "Apache-2.0",
      "download_bytes": 29638044192,
      "quality_rank": 80
    }
  ]
}
```

Use unique `gguf:` IDs, a repository, a variant and a positive byte count. Set `quality_rank` from 0 to 100 as your own recommendation preference. Omit the projector and Engram fields for ordinary text-only single-file models. The catalog accepts up to 200 entries in 1 MiB. Check the workspace warnings if an entry is invalid. Adding an entry does not initiate a transfer.

### OpenAI-compatible assistant

Use this option if you already operate a compatible endpoint or want a provider to host inference. Set `REWIND_OPENAI_BASE_URL` to its HTTPS API base including any version prefix, and `REWIND_OPENAI_MODEL` to the model name it serves. Rewind appends `/chat/completions`. For bearer authentication, store the key in `bin/model-secrets/provider-key` and set `REWIND_OPENAI_KEY_FILE=/etc/rewind/model-secrets/provider-key`. Plain HTTP is limited to loopback inside the worker container. The endpoint must support streaming responses and assistant tool calls.

External assistants require explicit consent for testing and assignment. An assigned external assistant receives prompts and tool results, which can contain private episode details. Review the provider's data policies before enabling it. Use a local assistant if all such data must stay on your computer.

## HTTP and MCP

Read the workspace with `GET /api/v1/models`. For an individual operation, send JSON to `POST /api/v1/models/{operation}` or call the MCP tool with the same name and fields. Use an authenticated session or an authorized credential. Model management requires administrator authority. A clipping-only credential cannot administer models. For the installed version's schema, read `GET /api/v1/openapi.json`.

| Task | Operations |
| --- | --- |
| Inspect and plan | `get_model_workspace`, `scan_processing_hardware`, `get_model_recommendations`, `browse_model_catalog`, `get_model_details`, `estimate_model_resources`, `plan_model_download` |
| Transfer | `install_model`, `import_model`, `get_model_downloads`, `pause_model_download`, `resume_model_download`, `cancel_model_download`, `prioritize_model_download`, `repair_model_download`, `rollback_model`, `remove_model` |
| Test and use | `load_model`, `unload_model`, `test_model`, `benchmark_model`, `cancel_model_benchmark`, `compare_models`, `consult_processing_model` |
| Set defaults | `get_model_resource_usage`, `get_processing_schedule`, `update_processing_preferences`, `assign_processing_model` |

For example, pass the following body to `plan_model_download` to inspect the files without downloading them.

```json
{"model": "gguf:qwen4-ud-iq4-xs"}
```

After reviewing the plan and accepting the license, an administrator can send this body to `install_model`.

```json
{
  "model": "gguf:qwen4-ud-iq4-xs",
  "operation_key": "studio-install-qwen4-001",
  "options": {"accept_license": true, "bandwidth_mbps": 50}
}
```

Use a unique `operation_key` for every change. Reuse it only for an identical retry. Poll `get_model_downloads` and use `model` plus `download_id` for queue controls. A custom GGUF install takes `options.repo`, `options.quant` and optional `options.revision`, `options.projector` and `options.engram`. Import uses `options.source` relative to the import folder. To restore a particular retained version, pass its digest as `options.revision`.

Run `test_model` with the model ID and a new operation key. Check the workspace for success before assigning it. For `assign_processing_model`, include `model`, `role` (for example, `assistant`), a new operation key and the workspace's current `revision` as `expected_revision`. Preference changes also require that revision. Refresh the workspace if another administrator has changed it.
