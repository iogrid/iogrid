import { describe, expect, it } from "vitest";
import { encodeSignature } from "@/lib/solana/siws";

describe("encodeSignature", () => {
  it("encodes a known byte sequence to base58", () => {
    // Input from bitcoin BIP-173 test vector: "Hello" → base58
    expect(encodeSignature(new Uint8Array([72, 101, 108, 108, 111]))).toBe(
      "9Ajdvzr",
    );
  });

  it("encodes the empty array to empty string", () => {
    expect(encodeSignature(new Uint8Array([]))).toBe("");
  });

  it("preserves leading zero bytes as leading '1's", () => {
    const out = encodeSignature(new Uint8Array([0, 0, 1]));
    expect(out.startsWith("11")).toBe(true);
  });
});
