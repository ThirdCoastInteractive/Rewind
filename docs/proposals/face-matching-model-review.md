> Historical design. Not the install or the running stack.

# Face matching review — 2026-10-25

## Findings in the current implementation

Rewind pins `buffalo_l` in `internal/vision/client.go`. The Python engine uses SCRFD detection at 640x640 and ArcFace recognition with landmark alignment. All embeddings are normalized before storage. Face matching uses a maximum cosine distance of 0.4 and requires a 0.05 gap from the runner-up identity. These are code defaults, not measured accuracy on this archive.

`GroupFaces` matches each observation against the nearest observation for each existing person. When no candidate is within the cutoff, three distinct video/30-second bins of support permit a new unnamed person. Existing unnamed identities are not merged by this operation.

`ReconcileAutomaticFaces` only moves automatic observations from an unnamed group into a named person in the same video. It requires at least three manually assigned target observations, five supported source observations, temporal coverage, reciprocal support, a distance margin, and no distinct-box co-occurrence. Two unnamed groups are never consolidated by this reconciliation. Naming a group alone does not create manual observation anchors. This is a concrete gap that can preserve duplicate cards independently of detector quality; it is not proof that it explains every reported duplicate.

## Model shortlist

| Candidate | Change | Assessment |
| --- | --- | --- |
| Existing buffalo_l | SCRFD-10GF + ResNet50/WebFace600K | Keep as the comparison baseline. |
| antelopev2 | Same detector family; ResNet100/Glint360K recognition | First integration candidate because the InsightFace/ONNX architecture is already present. A larger recognizer is not proof of fewer archive duplicates. |
| AdaFace R100 / WebFace12M | Quality-adaptive recognition training | Evaluate for compressed and low-quality face crops. Requires its own preprocessing and model adapter; do not treat it as a drop-in ArcFace weight file. |

Sources checked on 2026-10-25:

- https://github.com/deepinsight/insightface/blob/master/model_zoo/README.md
- https://github.com/mk-minchul/AdaFace
- https://arxiv.org/abs/2204.00964

The InsightFace pretrained model zoo specifies non-commercial research use. Existing installation explicitly requires accepting its model terms. Any new weight installation must preserve that explicit licensing step.

## Evaluation needed before selecting a replacement

Use user-confirmed same-person pairs and confirmed different-person examples from representative archive scenes, including small face panes, compression, pose changes, and near-identical frames. Keep a held-out evaluation set separate from threshold calibration. Measure false splits and false merges at comparable false-match rates, plus throughput and GPU memory. Include complete grouping output: pairwise recognition accuracy alone does not measure duplicate person cards.

For detection, measure missed and duplicate boxes separately from recognition. Compare the existing detector at its current input size against a higher-resolution recipe only if missed or poorly aligned small faces dominate. Version the inference recipe and model fingerprint, keep model embedding spaces separate, and preserve manual corrections during any re-index.

No alternative weights have been installed or benchmarked in this change. No thresholds, automatic assignments, or archive identities have been changed by the investigation.

## UI change

The unnamed gallery card now opens a name field directly. Saving an existing display name or alias returns inline merge confirmation; a new name saves on the same card. Confirmation rechecks the matching target and uses the existing transactional merge implementation. The picture and surrounding gallery stay in place. The dedicated management screen remains available for other workflows.

## Implemented follow-up

The selected default is now antelopev2, revision `51ca7e153bccebdbae224779e23c9c243e2fec85`. The old pack remains supported for compatibility, but Go requests, Python startup readiness and model canaries select antelopev2. Installed fingerprints keep the embedding spaces separate.

Unnamed reconciliation now finds strongly agreeing automatic groups sharing a video, checks all their current observations across the same tenant/model, rejects distinct-box co-occurrence, and preserves all human metadata and corrections. Each group requires three temporal bins; each pair requires centroid cosine distance <=0.15 and every observation within 0.25 of the other group's centroid. It recomputes after every merge, with up to eight merges per transaction, at most 128 local candidate identities, and 2,000 observations per group. These conservative thresholds are implementation gates, not measured archive accuracy. Historical IDs remain redirects and automatic observations retain automatic provenance.

The selected-video maintenance loop repairs existing groups before queuing replacement indexes. Named identities can carry across models through an unambiguous source-timestamp/box match; explicit saved corrections take precedence. Unnamed cards with only a retired representative and no current face evidence are omitted from the directory, so a replacement index does not leave obsolete blank cards.

Validation: focused Go tests, real pgvector integration scenarios (including three duplicates, manual/named protection, saved dismissals, co-occurrence, outliers, model/tenant separation, repeat runs and name preservation across orthogonal embedding spaces), vision-service tests, and real antelopev2 detector/recognizer inference. Runtime rollout uses `make up`.

The live lookup-index migration (195) was applied without restarting services. A read-only candidate query on the largest existing unnamed gallery completed in approximately 82 ms after query optimization and indexing; the initial query hit its 10-second timeout. This is a single observed query timing, not a general throughput benchmark. Current per-video unnamed counts range up to 79, below the 128-identity guard. The installed antelopev2 fingerprint is `48d84efe440d0e4e4ff9576eed86a4c2ebe52dd5850d8e79c6cbcf808b284285`.
