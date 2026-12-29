"""Offline SepFormer WSJ0-3Mix separation using pinned tensor weights."""
from functools import lru_cache
from pathlib import Path
import hashlib

FILES = {
    "encoder": "afdabc2f213c6391002088c0faade7253f62c1ad910c58b3c42a3147f3421451",
    "decoder": "4744290ae39cee1c011bbb33e437ccf7b5b94c6c3b70fef595b6b7d53c32b0b7",
    "masknet": "7c11786f74723c8e7021f6c9769057724c5e6833d1ed0f09fc935adfcb8a0078",
}


@lru_cache(maxsize=1)
def load_trio(root):
    import torch
    from speechbrain.lobes.models.dual_path import Encoder, Decoder, Dual_Path_Model, SBTransformerBlock

    def transformer():
        return SBTransformerBlock(num_layers=8, d_model=256, nhead=8, d_ffn=1024, dropout=0.,
                                  use_positional_encoding=True, norm_before=True)

    networks = {
        "encoder": Encoder(kernel_size=16, out_channels=256),
        "masknet": Dual_Path_Model(num_spks=3, in_channels=256, out_channels=256, num_layers=2,
                                   K=250, intra_model=transformer(), inter_model=transformer(),
                                   norm="ln", linear_layer_after_inter_intra=False, skip_around_intra=True),
        "decoder": Decoder(in_channels=256, out_channels=1, kernel_size=16, stride=8, bias=False),
    }
    for name, net in networks.items():
        path = Path(root) / (name + ".ckpt")
        with path.open("rb") as f:
            digest = hashlib.sha256()
            for block in iter(lambda: f.read(1048576), b""):
                digest.update(block)
            if digest.hexdigest() != FILES[name]:
                raise ValueError("unexpected three-speaker weights: " + name)
            f.seek(0)
            net.load_state_dict(torch.load(f, map_location="cpu", weights_only=True))
        net.eval()
    return networks


def split_three(samples, root):
    import torch
    import numpy as np
    from scipy.signal import resample_poly
    nets = load_trio(root)
    x = resample_poly(samples, 1, 2)
    x = np.pad(x, (0, (-len(x)) % 8))
    with torch.inference_mode():
        features = nets["encoder"](torch.from_numpy(x)[None])
        masks = nets["masknet"](features)
        pcm = nets["decoder"]((masks * features[None]).squeeze(1)).reshape(3, -1)
    out = resample_poly(pcm.numpy(), 2, 1, axis=-1)[:, :len(samples)]
    if out.shape != (3, len(samples)) or not np.isfinite(out).all():
        raise ValueError("invalid three-speaker audio")
    return np.ascontiguousarray(out, dtype="<f4")
