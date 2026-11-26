import type { ParameterSchema } from "../api/types";
import { Field } from "./ui";

export function defaultsFor(schema: ParameterSchema): Record<string, number | string> {
  return Object.fromEntries(Object.entries(schema).map(([name, rule]) => [name, rule.default ?? rule.enum?.[0] ?? ""]));
}

export function ParameterFields({ schema, values, onChange, omit = [] }: {
  schema: ParameterSchema;
  values: Record<string, number | string>;
  onChange: (values: Record<string, number | string>) => void;
  omit?: string[];
}) {
  const current = new Map(Object.entries(values));

  return <div className="grid2">{Object.entries(schema).filter(([name]) => !omit.includes(name)).map(([name, rule]) =>
    <Field key={name} label={name.replaceAll("_", " ")} hint={rule.minimum !== undefined ? `${rule.minimum}–${rule.maximum}` : undefined}>
      {rule.enum ? <select className="select" value={String(current.get(name) ?? rule.default ?? rule.enum[0])}
        onChange={(e) => onChange({ ...values, [name]: e.target.value })}>
        {rule.enum.map((value) => <option value={value} key={value}>{value}</option>)}
      </select> : <input className="input mono" type="number" min={rule.minimum} max={rule.maximum}
        step={rule.type === "integer" ? 1 : "any"} value={current.get(name) ?? rule.default ?? ""}
        onChange={(e) => onChange({ ...values, [name]: rule.type === "integer" ? e.target.valueAsNumber : Number(e.target.value) })} />}
    </Field>)}</div>;
}
