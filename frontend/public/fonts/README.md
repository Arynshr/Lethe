# Self-hosted fonts (first-party, served from `/fonts`, CSP `font-src 'self'`)

These two variable WOFF2 files are vendored here under SIL OFL 1.1:

- `inter-variable.woff2` — Inter 4.1 variable; source: `https://raw.githubusercontent.com/rsms/inter/v4.1/docs/font-files/InterVariable.woff2`; SHA-256: `693b77d4f32ee9b8bfc995589b5fad5e99adf2832738661f5402f9978429a8e3`; licence: `Inter-OFL.txt` (OFL-1.1).
- `jetbrains-mono-variable.woff2` — JetBrains Mono variable at upstream commit `02bb50b082dad9ef8a0f33ac393839202b760223`; source: `https://raw.githubusercontent.com/JetBrains/JetBrainsMono/02bb50b082dad9ef8a0f33ac393839202b760223/fonts/webfonts/JetBrainsMono%5Bwght%5D.woff2`; SHA-256: `31ec365b93e4bad6f202ce23352a56d01ca4462b2afc782ed2cf6fa42ca9ac0e`; licence: `JetBrainsMono-OFL.txt` (OFL-1.1).

The UI falls back to the system stack if an asset cannot be loaded. No npm dependency is used.
