// @vitest-environment jsdom
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { Callout } from "./callout";

describe("Callout", () => {
  it("assigns alert role for warning and destructive tones and status otherwise", () => {
    render(
      <>
        <Callout tone="warning">warn text</Callout>
        <Callout tone="destructive">err text</Callout>
        <Callout tone="info">info text</Callout>
      </>,
    );
    expect(screen.getAllByRole("alert")).toHaveLength(2);
    expect(screen.getByRole("status").textContent).toBe("info text");
  });
});
