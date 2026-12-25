import { beforeEach, describe, expect, it, vi } from "vitest";

// The factory keeps the real http.ts, and the Svelte rune module behind it, from loading.
vi.mock("./http", () => ({ request: vi.fn() }));

import { request } from "./http";
import { runSchedule } from "./api";

const mockRequest = vi.mocked(request);

describe("runSchedule", () => {
  beforeEach(() => {
    mockRequest.mockReset();
    mockRequest.mockResolvedValue(new Response("{}", { status: 200 }));
  });

  // A # in the name would start a URL fragment and send the POST to another path.
  it("escapes the schedule name in the URL", async () => {
    await runSchedule("standup #1");
    expect(mockRequest).toHaveBeenCalledWith("/api/schedules/standup%20%231/run", { method: "POST" });
  });
});
