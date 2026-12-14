import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import { api } from "../../api/endpoints";
import type { AdminUser, AdminWorker, Session } from "../../api/types";
import { Access } from "./access";

const session = (role: Session["role"]): Session => ({ token: "t", role, user_id: "u" }) as unknown as Session;
const worker = (over: Partial<AdminWorker> = {}): AdminWorker => ({
  id: "w1", name: "gpu-box", backend_type: "remote", cuda_available: true, gpu_count: 2, total_vram_mb: 24000, created_at: "2026-12-01T10:00:00Z", revoked: false, ...over,
});
const user = (over: Partial<AdminUser> = {}): AdminUser => ({ id: "u1", email: "ada@lethe.local", role: "admin", enabled: true, system: false, created_at: "2026-12-01T10:00:00Z", ...over });

const SECRET = "lw_SECRET_TOKEN_VALUE_123";
const PASSWORD = "Correct-Horse-Battery-9";

beforeEach(() => {
  sessionStorage.clear();
  vi.spyOn(api, "workers").mockResolvedValue({ items: [worker()], next_cursor: "" });
  vi.spyOn(api, "users").mockResolvedValue({ items: [user(), user({ id: "s", email: "system@lethe.invalid", system: true, role: "operator" })], next_cursor: "" });
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); });

const storageDump = () => JSON.stringify({ ...sessionStorage });

describe("access screen", () => {
  it("is for administrators only and calls nothing otherwise", () => {
    for (const role of ["viewer", "operator"] as const) {
      render(<Access session={session(role)} />);
      expect(screen.getByText("Administrators only.")).toBeVisible();
      cleanup();
    }
    expect(api.workers).not.toHaveBeenCalled();
    expect(api.users).not.toHaveBeenCalled();
  });

  it("lists workers and users with hardware hints, state and a system marker, and no credential fields", async () => {
    render(<Access session={session("admin")} />);
    expect(await screen.findByText("gpu-box")).toBeVisible();
    expect(screen.getByText("2 GPU, 24000 MB")).toBeVisible();
    expect(await screen.findByText("ada@lethe.local")).toBeVisible();
    expect(screen.getByText("system")).toBeVisible();
    expect(document.body.textContent).not.toMatch(/password_hash|token_hash|lw_/);
  });

  it("can reach later pages of users and workers", async () => {
    const users = vi.spyOn(api, "users").mockResolvedValueOnce({ items: [user()], next_cursor: "users-page-2" })
      .mockResolvedValueOnce({ items: [user({ id: "u2", email: "later@lethe.local" })], next_cursor: "" });
    const workers = vi.spyOn(api, "workers").mockResolvedValueOnce({ items: [worker()], next_cursor: "workers-page-2" })
      .mockResolvedValueOnce({ items: [worker({ id: "w2", name: "later-worker" })], next_cursor: "" });
    render(<Access session={session("admin")} />);
    fireEvent.click(await screen.findByText("Next users"));
    fireEvent.click(await screen.findByText("Next workers"));
    expect(await screen.findByText("later@lethe.local")).toBeVisible();
    expect(await screen.findByText("later-worker")).toBeVisible();
    expect(users).toHaveBeenCalledWith("users-page-2");
    expect(workers).toHaveBeenCalledWith("workers-page-2");
  });

  it("shows a created worker's token once, keeps it out of storage, and drops it on dismiss", async () => {
    vi.spyOn(api, "createWorker").mockResolvedValue({ id: "w2", token: SECRET });
    render(<Access session={session("admin")} />);
    fireEvent.change(await screen.findByLabelText("Name"), { target: { value: "new-box" } });
    fireEvent.click(screen.getByText("Create worker"));
    const box = await screen.findByLabelText("Worker token");
    expect(box).toHaveValue(SECRET);
    expect(box).toHaveAttribute("readonly");
    expect(storageDump()).not.toContain(SECRET);
    fireEvent.click(screen.getByText("I have stored it"));
    await waitFor(() => expect(screen.queryByLabelText("Worker token")).toBeNull());
    expect(document.body.textContent).not.toContain(SECRET);
    expect(storageDump()).not.toContain(SECRET);
  });

  it("drops a displayed token when the screen unmounts (navigation or sign-out)", async () => {
    vi.spyOn(api, "createWorker").mockResolvedValue({ id: "w2", token: SECRET });
    const { unmount } = render(<Access session={session("admin")} />);
    fireEvent.change(await screen.findByLabelText("Name"), { target: { value: "x" } });
    fireEvent.click(screen.getByText("Create worker"));
    await screen.findByLabelText("Worker token");
    unmount();
    expect(document.body.textContent).not.toContain(SECRET);
  });

  it("keeps a one-time token visible through an ordinary rerender until the admin dismisses it", async () => {
    vi.spyOn(api, "createWorker").mockResolvedValue({ id: "w2", token: SECRET });
    const admin = session("admin");
    const { rerender } = render(<Access session={admin} />);
    fireEvent.change(await screen.findByLabelText("Name"), { target: { value: "new-box" } });
    fireEvent.click(screen.getByText("Create worker"));
    expect(await screen.findByLabelText("Worker token")).toHaveValue(SECRET);
    rerender(<Access session={admin} />);
    expect(screen.getByLabelText("Worker token")).toHaveValue(SECRET);
  });

  it("requires a second click to rotate, then shows the new token once", async () => {
    const rotate = vi.spyOn(api, "rotateWorker").mockResolvedValue({ token: SECRET });
    render(<Access session={session("admin")} />);
    fireEvent.click(await screen.findByText("Rotate token"));
    expect(rotate).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText("Confirm"));
    await waitFor(() => expect(rotate).toHaveBeenCalledWith("w1"));
    expect(await screen.findByLabelText("Worker token")).toHaveValue(SECRET);
  });

  it("requires a second click to revoke and offers no actions on a revoked worker", async () => {
    const revoke = vi.spyOn(api, "revokeWorker").mockResolvedValue(undefined);
    render(<Access session={session("admin")} />);
    fireEvent.click(await screen.findByText("Revoke"));
    expect(revoke).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText("Confirm"));
    await waitFor(() => expect(revoke).toHaveBeenCalledWith("w1"));
    cleanup();
    vi.spyOn(api, "workers").mockResolvedValue({ items: [worker({ revoked: true })], next_cursor: "" });
    render(<Access session={session("admin")} />);
    await screen.findByText("gpu-box");
    expect(screen.queryByText("Rotate token")).toBeNull();
  });

  it("clears the password field the moment a user is submitted, on success and on failure", async () => {
    const create = vi.spyOn(api, "createUser").mockRejectedValueOnce(new ApiError("conflict", "conflict")).mockResolvedValueOnce({ id: "n" });
    render(<Access session={session("admin")} />);
    const email = await screen.findByLabelText("Email");
    const pw = screen.getByLabelText("Initial password");
    expect(pw).toHaveAttribute("type", "password");
    expect(pw).toHaveAttribute("autocomplete", "new-password");
    const button = screen.getByText("Create user");
    fireEvent.change(email, { target: { value: "new@lethe.local" } });
    fireEvent.change(pw, { target: { value: "short" } });
    expect(button).toBeDisabled();
    fireEvent.change(pw, { target: { value: PASSWORD } });
    fireEvent.click(button);
    expect(pw).toHaveValue(""); // cleared synchronously, before the request settles
    await waitFor(() => expect(create).toHaveBeenCalledWith({ email: "new@lethe.local", password: PASSWORD, role: "viewer" }));
    expect(await screen.findByText("conflict")).toBeVisible();
    expect(pw).toHaveValue("");
    fireEvent.change(pw, { target: { value: PASSWORD } });
    fireEvent.click(screen.getByText("Create user"));
    await screen.findByRole("status");
    expect(pw).toHaveValue("");
    expect(document.body.textContent).not.toContain(PASSWORD);
    expect(storageDump()).not.toContain(PASSWORD);
  });
});
