# Leaflet 1.9.4

The map library of the web UI, as published on npm (`leaflet@1.9.4`, tarball
SHA-1 `23fae724e282fa25745aff82ca4d394748db7d8d`), BSD 2-Clause (LICENSE):

- `leaflet-src.esm.js`: `dist/leaflet-src.esm.js`, the ES module build, with
  its last line (the `sourceMappingURL` comment) removed, since the map file
  is not shipped;
- `leaflet.css`: `dist/leaflet.css`, unchanged. The images it names
  (`images/layers.png`, `images/marker-icon.png`) are not shipped: the UI
  uses neither the layers control nor the default marker.

To update: `npm pack leaflet@<version>`, check the tarball against the
registry's checksum, and copy the two files again.
