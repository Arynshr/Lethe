import security from "eslint-plugin-security";
import tseslint from "typescript-eslint";

const securityRules = Object.fromEntries(
  Object.keys(security.configs.recommended.rules).map((rule) => [rule, "error"]),
);

export default tseslint.config(
  { ignores: ["dist/**"] },
  ...tseslint.configs.recommended,
  {
    files: ["**/*.{ts,tsx}"],
    plugins: { security },
    rules: {
      ...securityRules,
      "no-eval": "error",
      "no-new-func": "error",
      "no-restricted-globals": ["error", "localStorage"],
      "no-restricted-properties": [
        "error",
        { property: "innerHTML", message: "Render untrusted values as React text." },
        { object: "document", property: "write", message: "document.write is forbidden." },
      ],
      "no-restricted-syntax": [
        "error",
        {
          selector: "JSXAttribute[name.name='dangerouslySetInnerHTML']",
          message: "dangerouslySetInnerHTML is forbidden.",
        },
      ],
    },
  },
);
