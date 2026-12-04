import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { parse } from "yaml";
import { configProblem, configScalar } from "./configFields";
import { YAML_FIELDS } from "./yamlFields";
import { PAPER_GLOBAL_FIELDS } from "./paperGlobalFields";

describe("configuration field catalogue", () => {
  it("keeps the protected form's IDs, literal paths, types and integer ranges aligned with OpenAPI PaperGlobal schemas", () => {
    const spec = parse(readFileSync(new URL("../../../../api/openapi.yaml", import.meta.url), "utf8"));
    const valuesSchema = spec.components.schemas.PaperGlobalValues as {
      maxProperties: number;
      properties: Record<string, { type: string }>;
    };
    const patchAllOf = spec.components.schemas.PaperGlobalPatchValues.allOf as Array<{
      properties?: Record<string, { type?: string; minimum?: number; maximum?: number }>;
    }>;
    const patchProperties = Object.assign({}, ...patchAllOf.map((part) => part.properties ?? {}));
    const expected = Object.entries(valuesSchema.properties)
      .map(([id, prop]) => ({
        id,
        path: id.split("."),
        type: prop.type === "string" ? "text" : prop.type,
        ...(prop.type === "integer"
          ? { min: patchProperties[id]?.minimum, max: patchProperties[id]?.maximum }
          : {}),
      }))
      .sort((a, b) => a.id.localeCompare(b.id));
    const panel = PAPER_GLOBAL_FIELDS.map((field) => ({
      id: field.path.join("."),
      path: field.path,
      type: field.type,
      ...(field.type === "integer" ? { min: field.min, max: field.max } : {}),
    })).sort((a, b) => a.id.localeCompare(b.id));
    expect(expected).toHaveLength(valuesSchema.maxProperties);
    expect(panel).toEqual(expected);
  });

  it("has 16/18/18/18 ordinary fields and complete bilingual copy without inventing integer ranges", () => {
    expect(Object.fromEntries(Object.entries(YAML_FIELDS).map(([path, fields]) => [path, fields.length]))).toEqual({
      "bukkit.yml": 16, "spigot.yml": 18, "config/paper-world-defaults.yml": 18, "purpur.yml": 18,
    });
    const fields = [...Object.values(YAML_FIELDS).flat(), ...PAPER_GLOBAL_FIELDS];
    expect(new Set(fields.map((field) => field.id)).size).toBe(90);
    for (const language of ["en-US", "zh-CN"]) {
      const copy = JSON.parse(readFileSync(new URL(`../../i18n/resources/${language}/files.json`, import.meta.url), "utf8"));
      for (const field of fields) {
        expect(copy[`config_field_${field.id}`], field.id).toBeTruthy();
        if (field.hint) expect(copy[field.hint], field.hint).toBeTruthy();
      }
    }
    for (const field of Object.values(YAML_FIELDS).flat()) {
      if (field.type !== "integer") continue;
      expect(field.min).toBeUndefined();
      expect(field.max).toBeUndefined();
    }
  });

  it("preserves integer precision and validates only the documented scalar constraints", () => {
    const integer = YAML_FIELDS["bukkit.yml"].find((field) => field.id === "bukkit_monsters")!;
    expect(configScalar(integer, "9007199254740993")).toBe(9007199254740993n);
    expect(configProblem(integer, "-2147483649")).toBeUndefined();
    expect(configProblem(integer, "")).toBe("integer");
    expect(configProblem(integer, "1.5")).toBe("integer");
    const text = PAPER_GLOBAL_FIELDS.find((field) => field.id === "global_no_permission")!;
    expect(configProblem(text, "x\0y")).toBe("text");
    expect(configProblem(text, "界".repeat(1365))).toBeUndefined();
    expect(configProblem(text, "界".repeat(1366))).toBe("text");
  });
});
