import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import { useState } from "react";
import { useQuery } from "./use-query";

afterEach(cleanup);

it("clears results from a previous selection while the next request loads", async () => {
  let resolveNext: ((value: string) => void) | undefined;
  function Example() {
    const [key, setKey] = useState("first");
    const q = useQuery(() => key === "first" ? Promise.resolve("first result") : new Promise<string>((resolve) => { resolveNext = resolve; }), [key]);
    return <><button onClick={() => setKey("second")}>Next</button><span>{q.data ?? "Loading"}</span></>;
  }
  render(<Example />);
  expect(await screen.findByText("first result")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "Next" }));
  expect(screen.getByText("Loading")).toBeVisible();
  resolveNext?.("second result");
  expect(await screen.findByText("second result")).toBeVisible();
});
