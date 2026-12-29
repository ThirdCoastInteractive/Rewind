import fs from 'fs';
import path from 'path';
import { randomUUID } from 'crypto';

// atomicReplace stages beside the destination so rename stays on one volume.
// A failed replacement leaves the prior destination untouched.
export function atomicReplace(destination, contents, filesystem = fs) {
  const staged = path.join(path.dirname(destination), `.${path.basename(destination)}.${randomUUID()}.tmp`);
  try {
    filesystem.writeFileSync(staged, contents, { flag: 'wx' });
    filesystem.renameSync(staged, destination);
  } catch (error) {
    try { filesystem.unlinkSync(staged); } catch (cleanupError) {
      if (cleanupError.code !== 'ENOENT') throw cleanupError;
    }
    throw new Error(`Could not replace generated asset ${destination}: ${error.message}`, { cause: error });
  }
}
