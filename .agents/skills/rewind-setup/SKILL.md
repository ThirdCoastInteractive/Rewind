---
name: rewind-setup
description: Guide a streamer through installing self-hosted Rewind, starting and updating Docker services, connecting Codex or another MCP agent, and testing model and hardware readiness.
---

# Set up Rewind

Use the [installation guide](../../../docs/getting-started.md). Start with the user's platform and the screen they have open. Keep setup codes, credentials and private configuration off stream and out of chat.

## Start locally

1. Install and open Docker Desktop. Extract the full Rewind release ZIP into a permanent folder. On Windows run **Start Rewind.cmd** and on Linux run `bash scripts/start-rewind.sh`.
2. Use a writable recordings folder on a connected drive with sufficient space. Help the user choose transcription and agent options. Manual editing works without a model.
3. Let the launcher show download progress and open the local page. Have the user privately enter the setup code and create their account. Use the actual browser address including any alternate port.
4. For an existing installation, use the same launcher and choose **Start** or **Diagnose**. Check Linux container mode, engine readiness, free space, recording drive access and image availability. Preserve existing settings and volumes.

## Choose processing

Open [Models & processing](../../../docs/models.md) at `/models`. Read `get_model_workspace` for saved assignments, task preferences, the processing worker's hardware and outstanding transfers. An administrator can run `scan_processing_hardware` and inspect `get_model_recommendations`. Compare available memory during normal streaming with each model's estimate. Report unknown or unsupported acceleration explicitly.

For a local assistant, compare compatible GGUF variants with `browse_model_catalog` and `get_model_details`. Planning downloads and managing models require administrator access. A clipping editor token alone cannot perform setup. Use `plan_model_download` to verify the source, license and space for all GGUF shards and any projector. With installation and license acceptance authorized, use `install_model` with `options.accept_license:true`. Follow `get_model_downloads` and use `resume_model_download` for interrupted transfers.

Run `test_model` and wait for a successful result. For Ollama, llama.cpp or an explicitly selected external assistant, use `benchmark_model` with `level:editorial` and inspect `compare_models`. Other runtimes such as Whisper use `test_model` alone. External tests and assignment require explicit consent and `options.allow_external:true`. External benchmarks use synthetic input only. Omit `video_id` for those tests. Report failed editorial checks even when basic inference works.

Preserve existing choices until a change is requested. Use `assign_processing_model` with the compatible tested model, role and latest workspace `expected_revision`. Refresh the revision before each preference change. Use a unique `operation_key` per write and reuse it only for an identical retry.

Inspect Setup or call `get_rewind_capabilities` and `get_processing_readiness`. Check container memory, CPU, usable acceleration, disk space and the requested model's readiness. Explain download size and resource use before installation. Choose lightweight manual work for constrained machines, transcription for speech search or advanced analysis when supported and wanted. Use CPU when acceleration is unavailable. For an optional NVIDIA setup on Windows or Linux x64, finish active work, then choose **7 Acceleration** in the launcher. Let Docker test access before downloading CUDA. Run the chosen model’s inference check and verify the device. To return to CPU, change both the launcher and any explicit model device setting. For local processing, confirm results on a short selected recording. A healthy service alone leaves inference unverified.

## Connect an agent

Follow the [connection guide](../../../docs/mcp.md). Use the local Streamable HTTP address ending in `/mcp`. Have the user create an individual credential with the minimum necessary access and enter it privately in their client. Reserve profile writing for expressly trusted editors. Keep tokens out of repositories and generated prompts.

From the actual connected client call `test_agent_connection` and check identity and permissions, then make a read-only request. Confirm activity in Rewind. On failure check local reachability, the selected port, revoked tokens and duplicate bearer prefixes. A cloud client's localhost points to its own host. Revoke exposed credentials. Once connected, follow [rewind-clip](../rewind-clip/SKILL.md) only for a requested assignment.

## Update Rewind

Use **Check updates** in the launcher on the computer running Docker. Finish active captures and exports before choosing **Update**. The launcher pulls the configured images and starts Rewind with the existing settings. Use **Diagnose** to check service status if startup fails. Never remove volumes or replace a working archive to troubleshoot a connection.
