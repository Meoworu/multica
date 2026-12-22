// The isolated settings window cannot load the renderer stylesheet.
export const metricsStyles = `
:root {
  color-scheme: light dark;
  --ink: light-dark(#19191c, #f4f4f5);
  --muted: light-dark(#606069, #adadb7);
  --line: light-dark(#e4e4e7, #38383e);
  --field: light-dark(#cfcfd6, #53535b);
  --surface: light-dark(#fff, #19191c);
  --subtle: light-dark(#f6f6f8, #252529);
  --brand: light-dark(#165ecc, #83b7ff);
  --success: light-dark(#137044, #76daa1);
  --error: light-dark(#bb3037, #ff9499);
  font: 14px/1.5 system-ui, sans-serif;
  color: var(--ink);
  background: var(--surface);
  accent-color: var(--brand);
  caret-color: var(--brand);
}
* { box-sizing: border-box }
body { margin: auto; max-width: 800px; padding: 26px 32px }
h1, h2, p, ul { margin: 0 }
h1 { font-size: 22px; letter-spacing: -.02em }
h2 { font-size: 15px; font-weight: 600 }
header, .row, .actions, .inline, .stats { display: flex; align-items: center; gap: 12px }
header, .row { justify-content: space-between }
#mode, small, summary, .hint, output { font-size: 13px; color: var(--muted) }
#mode { display: flex; align-items: center; gap: 7px }
#mode::before { content: ""; height: 7px; width: 7px; border-radius: 50%; background: currentColor }
#mode.active, output[data-state=success] { color: var(--success) }
.stats {
  margin: 17px 0 0;
  background: var(--subtle);
  border-radius: 8px;
  padding: 12px 16px;
  flex-wrap: wrap;
  gap: 6px 22px;
  color: var(--muted);
  font-size: 13px;
  font-variant-numeric: tabular-nums;
}
.stats strong { margin-inline-start: 5px; color: var(--ink); font-size: 15px }
.stats .last { margin-inline-start: auto }
.stats .failure, #reason, output[data-state=error] { color: var(--error) }
#reason { margin-top: 8px; overflow-wrap: anywhere; font-size: 13px }
section { padding: 21px 0; border-bottom: 1px solid var(--line) }
section:last-of-type { border: 0; padding-bottom: 0 }
.hint { margin-top: 3px }
label, summary, button, input[type=checkbox] { cursor: pointer }
.check:not([hidden]) { display: flex; align-items: center; gap: 8px; font-size: 13px }
.history { margin-top: 14px }
input[type=checkbox] { margin: 0; width: 16px; height: 16px; flex: none }
input[role=switch] {
  appearance: none; width: 34px; height: 20px; border-radius: 10px;
  background: var(--muted); padding: 3px;
}
input[role=switch]::before {
  content: ""; display: block; width: 14px; height: 14px; border-radius: 50%; background: white;
}
input[role=switch]:checked { background: var(--brand) }
input[role=switch]:checked::before { margin-left: auto }
summary:hover { color: var(--ink) }
details { margin-top: 12px }
ul { padding: 10px 0 0; display: grid; grid-template-columns: repeat(auto-fit,minmax(150px,1fr)); gap: 4px; list-style: none; font-size: 13px }
.field { display: grid; gap: 6px; margin-top: 14px; font-size: 13px; font-weight: 500 }
.field label { cursor: text }
input:not([type=checkbox]) {
  width: 100%; min-width: 0; border: 1px solid var(--field); border-radius: 7px;
  background: var(--surface); color: inherit; font: 400 14px/20px system-ui; padding: 8px 10px;
}
input:disabled { background: var(--subtle) }
input::placeholder { color: var(--muted) }
:focus-visible { outline: 2px solid var(--brand); outline-offset: 2px }
small { overflow-wrap: anywhere; font-weight: 400 }
.actions { margin-top: 22px; gap: 8px; flex-wrap: wrap }
button {
  background: var(--surface); color: var(--ink); font: 500 13px/20px system-ui;
  border: 1px solid var(--field); padding: 7px 15px; border-radius: 7px;
}
button:hover { background: var(--subtle) }
button:active { border-color: var(--muted) }
button:disabled { opacity: .6; cursor: default }
#restore { margin-right: auto; color: var(--muted); border-color: transparent; padding-inline: 8px }
#save { color: var(--surface); background: var(--ink); border-color: transparent; min-width: 80px }
#save:hover { background: color-mix(in srgb,var(--ink) 85%,var(--surface)) }
output { display: block; margin-top: 10px; text-align: right; min-height: 20px }
.inline button { flex: none }
@media (max-width: 560px) {
  body { padding: 18px }
  .stats .last { width: 100% }
  button { padding-inline: 10px }
}
@media (forced-colors: active) { input[role=switch] { appearance: auto } }
`;

export const queueStyles = `
body { max-width: 1180px }
#queue { border-top: 1px solid var(--line); margin-top: 12px }
#queue .row { flex-wrap: wrap }
#grid { overflow-x:auto; margin:14px 0 }
table { width:100%; min-width:850px; border-collapse:collapse; text-align:left; font-size:13px }
th,td { padding:9px; border-bottom:1px solid var(--line); overflow-wrap:anywhere; max-width:175px }
th { background:var(--subtle); white-space:nowrap; font-weight:500 }
td:first-child { min-width:130px }
td small { display:block }
td button { padding:4px 8px; white-space:nowrap }
#empty { padding:24px; text-align:center; color:var(--muted) }
#batch:enabled { color:var(--surface);background:var(--ink) }
#notice,#warning,#confirm { color:var(--error) }
dialog { background:var(--surface);color:var(--ink);border:1px solid var(--line);border-radius:10px;width:min(520px,92vw);padding:20px }
dialog::backdrop { background:rgb(0 0 0 / 35%) }
dl { display:grid;grid-template-columns: minmax(100px,36%) 1fr;gap:8px }
dt { color:var(--muted) }
dd { margin:0;overflow-wrap:anywhere }
#candidates { display:block;overflow-wrap:anywhere;max-height:34vh;overflow-y:auto }
#candidates li { padding:6px 0 }
#storage { margin:20px 0 8px }
`;
