import { beforeEach, describe, expect, it, vi } from "vitest";

// The factory keeps the real http.ts, and the Svelte rune module behind it, from loading.
vi.mock("./http", () => ({ request: vi.fn() }));

import { request } from "./http";
import { deleteCredential } from "./api";

const mockRequest = vi.mocked(request);

describe("deleteCredential", () => {
  beforeEach(() => mockRequest.mockReset());

  it("resolves when the daemon deletes the credential", async () => {
    mockRequest.mockResolvedValue(new Response('{"status":"deleted"}', { status: 200 }));
    await expect(deleteCredential("x")).resolves.toBeUndefined();
    expect(mockRequest).toHaveBeenCalledWith("/api/credentials/x", { method: "DELETE" });
  });

  // The Credentials modal only shows an error when this rejects.
  it("rejects with the daemon's message when it refuses the delete", async () => {
    mockRequest.mockResolvedValue(new Response("credential store unavailable", { status: 400 }));
    await expect(deleteCredential("x")).rejects.toThrow("credential store unavailable");
  });
});
