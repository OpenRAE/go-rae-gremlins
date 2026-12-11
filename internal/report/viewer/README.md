# HTML report viewer

This directory holds the viewer of the HTML report. See [ADR 0014](../../../docs/adr/0014-html-report.md).
Do not edit the files. Replace them together when you update the viewer.

| Item | Value |
| --- | --- |
| Package | npm `mutation-testing-elements` 3.9.0 |
| Download | <https://registry.npmjs.org/mutation-testing-elements/-/mutation-testing-elements-3.9.0.tgz> |
| npm integrity | `sha512-3G4GhBO8Wc/ZrqOJ5uT8AbM1h/ew9kfX0MIlpy59gWu/amMZyKH3TreKAOMwwXNibhZMOL7A3n5nFvhYWLdtYQ==` |
| Source revision | `00aa7bdc1da9df9f474e363cd70041ef4d389b4e` (`gitHead` of the package) |
| File | `dist/mutation-test-elements.js`, unchanged |
| SHA-256 | `751fb010242b0b44e32d84fe7fe0b9ff1da182823b94f59f5c52b001fcfc163b` |
| License | Apache-2.0. `THIRD_PARTY_NOTICES.txt` gives the licenses of the bundled code. |
| Report schema | `mutation-testing-report-schema` 3.9.0, schema version 2. The tests use its `dist/src/mutation-testing-report-schema.json`, unchanged, as `../testdata/mutation-testing-report-schema.json`. |

The file has no final line feed.
The trailing-whitespace and end-of-file hooks do not change this directory.
The root `.gitattributes` file stops line-ending conversion of the viewer and the schema file on checkout.

To update the viewer, do these steps:

1. Download the new package and check its npm integrity.
2. Replace `mutation-test-elements.js` with the unchanged file of the package.
3. Replace the schema file in `../testdata` with the schema of the same release.
4. Update the licenses in `THIRD_PARTY_NOTICES.txt` and the values in this table.
5. Run the tests of `internal/report`, and open a report in a browser with no network access.
