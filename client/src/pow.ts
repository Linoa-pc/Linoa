import { sha256 } from '@noble/hashes/sha2.js';
import { utf8ToBytes } from '@noble/hashes/utils.js';

export function hasLeadingZeroBits(sum: Uint8Array, bits: number): boolean {
  if (bits < 0) return false;
  const full = Math.floor(bits / 8);
  const rem = bits % 8;
  if (full > sum.length) return false;
  for (let i = 0; i < full; i++) {
    if (sum[i] !== 0) return false;
  }
  if (rem > 0) {
    if (full >= sum.length) return false;
    const mask = (0xff << (8 - rem)) & 0xff;
    if ((sum[full] & mask) !== 0) return false;
  }
  return true;
}

// Finds a nonce such that SHA-256(`${challenge}:${nonce}`) has the required
// number of leading zero bits. Yields periodically so the UI stays responsive.
export async function solveProofOfWork(challenge: string, difficulty: number): Promise<string> {
  const prefix = utf8ToBytes(challenge + ':');
  const encoder = new TextEncoder();
  for (let nonce = 0; ; nonce++) {
    const nonceBytes = encoder.encode(String(nonce));
    const input = new Uint8Array(prefix.length + nonceBytes.length);
    input.set(prefix, 0);
    input.set(nonceBytes, prefix.length);
    const digest = sha256(input);
    if (hasLeadingZeroBits(digest, difficulty)) {
      return String(nonce);
    }
    if ((nonce & 0x7ff) === 0) {
      await new Promise((resolve) => setTimeout(resolve, 0));
    }
    if (nonce > 0x3fffffff) {
      throw new Error('Proof-of-work nonce space exhausted');
    }
  }
}
