You are comparing a UI mockup image against a rendered capture image.

- Mockup: {{.Mockup}}
- Capture: {{.Capture}}

## Instructions
- Read both images carefully and compare layout, colors, borders, spacing, alignment, and text.
- If they match visually with no meaningful departures, return verdict `"match"` and an empty defects list.
- If there are concrete visual departures, return verdict `"mismatch"` and list each departure clearly.
- Return ONLY valid JSON matching this schema:
  {"verdict":"match|mismatch","defects":["short description of each visual difference"]}
