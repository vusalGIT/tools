package ui

// css gives every widget explicit dark colours, so neither the desktop theme
// nor the user's gtk.css colour overrides can make parts of the window light.
const css = `
window, window.background, scrolledwindow, viewport, box, grid {
  background-color: #1e1f22; color: #e6e6e6;
}
headerbar, headerbar:backdrop {
  background: #17181a; color: #e6e6e6; border-bottom: 1px solid #0e0f10; box-shadow: none;
}
headerbar box, windowhandle box { background: transparent; }
label, frame > label { color: #e6e6e6; }
.dim-label { color: #a0a3a8; }
entry, passwordentry {
  background: #2b2d31; color: #f0f0f0; border: 1px solid #45474d; border-radius: 6px; caret-color: #f0f0f0;
}
entry > text, passwordentry > text { background: transparent; color: #f0f0f0; }
entry image, passwordentry image { color: #c8c8c8; }
entry:focus-within, passwordentry:focus-within { border-color: #4c8dff; }
selection, text selection, label selection { background-color: #355c99; color: #ffffff; }
button, dropdown > button {
  background: #34363b; color: #f0f0f0; border: 1px solid #4a4d53; border-radius: 6px; box-shadow: none; text-shadow: none;
}
button:hover, dropdown > button:hover { background: #404349; }
button box, button label, button arrow { background: transparent; color: inherit; }
button.suggested-action { background: #2d6cdf; border-color: #2d6cdf; color: #ffffff; }
button.suggested-action:hover { background: #3b7af0; }
button.destructive-action { background: #b3323a; border-color: #b3323a; color: #ffffff; }
button.destructive-action:hover { background: #c93d46; }
headerbar button, windowcontrols button { background: transparent; border-color: transparent; }
popover, popover > contents, popover > arrow, popover box, popover scrolledwindow, popover viewport, listview {
  background: #2b2d31; color: #f0f0f0;
}
popover > contents { border: 1px solid #45474d; }
listview > row { color: #f0f0f0; }
listview > row:hover, listview > row:selected { background: #3d4046; color: #ffffff; }
listview > row label, listview > row box, listview > row image { background: transparent; }
switch { background: #45474d; border: 1px solid #55585e; }
switch:checked { background: #2d6cdf; border-color: #2d6cdf; }
switch > slider { background: #e6e6e6; border: none; box-shadow: none; }
switch image { color: transparent; }
frame { border: 1px solid #3a3c41; border-radius: 8px; }
textview, textview > text { background-color: #141517; color: #d4d4d4; }
scrollbar { background: transparent; }
scrollbar slider { background: #5a5d63; }
tooltip, tooltip box { background: #101113; color: #f0f0f0; }
button:disabled, entry:disabled, passwordentry:disabled, switch:disabled, dropdown:disabled { opacity: 0.55; }
.big { font-size: 1.3em; font-weight: bold; padding: 14px 40px; }
.on { color: #4fd18b; }
.errorbox { background: #3b1f22; color: #ffb4b4; border: 1px solid #b3323a; border-radius: 8px; padding: 10px; }
.heading { font-size: 1.1em; font-weight: bold; }
list { background-color: #1e1f22; }
list > row { background-color: #26282c; color: #e6e6e6; border: 1px solid #3a3c41; border-radius: 8px; margin-bottom: 8px; }
list > row box, list > row label, list > row stack, list > row editablelabel { background: transparent; }
list > row .dim-label { color: #a0a3a8; }
list > row .on { color: #4fd18b; }
editablelabel { color: #f0f0f0; font-weight: bold; }
editablelabel.editing text { background-color: #2b2d31; color: #f0f0f0; }
.device { padding: 10px; }
.empty { padding: 24px; }
`
