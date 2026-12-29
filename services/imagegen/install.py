"""Explicit SDXL-Lightning install.

Inference does not call this module. The operator passes the UNet oid and the
base-model sha256 from the Stability card. A missing base hash exits before
any download. The stamp is written only after both files match.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import sys

UNET_REPO = "ByteDance/SDXL-Lightning"
UNET_FILE = "sdxl_lightning_4step_unet.safetensors"
UNET_SHA = "39a90a8a2a25c1372633c1e8eb1a96f85eab937bcb58cfc6ec9baf66242ec23c"
BASE_REPO = "stabilityai/stable-diffusion-xl-base-1.0"
LICENSE = "openrail++"


def sha256_file(path):
    digest = hashlib.sha256()
    with open(path, "rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def main(argv):
    parser = argparse.ArgumentParser(description="Install SDXL-Lightning weights. Inference never runs this.")
    parser.add_argument("--accept-license", required=True)
    parser.add_argument("--unet-sha256", required=True)
    parser.add_argument("--base-sha256", required=True, help="sha256 from stabilityai/stable-diffusion-xl-base-1.0")
    parser.add_argument("--dest", default=os.environ.get("IMAGEGEN_MODEL_DIR", "/models/imagegen"))
    args = parser.parse_args(argv)
    if args.accept_license != LICENSE:
        print("license must be openrail++", file=sys.stderr)
        return 2
    if args.unet_sha256 != UNET_SHA:
        print("unet sha256 does not match the published LFS oid", file=sys.stderr)
        return 2
    base_sha = args.base_sha256.strip()
    if not base_sha or base_sha.startswith("<"):
        print("pass --base-sha256 from the Stability model card; this script does not invent one", file=sys.stderr)
        return 2
    dest = args.dest
    os.makedirs(dest, exist_ok=True)
    from huggingface_hub import hf_hub_download, snapshot_download

    unet_path = hf_hub_download(UNET_REPO, UNET_FILE, local_dir=dest)
    got = sha256_file(unet_path)
    if got != UNET_SHA:
        print(f"downloaded unet sha256 {got} != {UNET_SHA}", file=sys.stderr)
        return 3
    base_dir = os.path.join(dest, "sdxl-base")
    snapshot_download(BASE_REPO, local_dir=base_dir, local_dir_use_symlinks=False)
    # The operator's base hash is checked against the fp16 UNet when that file
    # is present. Other card files are still required for the pipeline.
    base_unet = os.path.join(base_dir, "unet", "diffusion_pytorch_model.fp16.safetensors")
    if not os.path.isfile(base_unet):
        base_unet = os.path.join(base_dir, "unet", "diffusion_pytorch_model.safetensors")
    if not os.path.isfile(base_unet):
        print("base UNet file missing after snapshot", file=sys.stderr)
        return 3
    got_base = sha256_file(base_unet)
    if got_base != base_sha:
        print(f"base sha256 {got_base} != {base_sha}", file=sys.stderr)
        return 3
    stamp_path = os.environ.get("IMAGEGEN_STAMP", os.path.join(dest, "installed.json"))
    body = {
        "model_id": UNET_REPO,
        "license": LICENSE,
        "unet": unet_path,
        "unet_sha256": UNET_SHA,
        "base_dir": base_dir,
        "base_sha256": got_base,
        "scheduler": "EulerDiscreteScheduler",
        "timestep_spacing": "trailing",
        "steps": 4,
        "guidance_scale": 0,
    }
    tmp = stamp_path + ".tmp"
    with open(tmp, "w", encoding="utf-8") as handle:
        json.dump(body, handle)
        handle.write("\n")
    os.replace(tmp, stamp_path)
    print(stamp_path)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
