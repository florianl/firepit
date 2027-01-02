# CHANGELOG

## Untagged

- Add Spectrogram view
- Add support for CUDA frames
- Add Clear button and `POST /api/clear` to remove all profiles
- Add experimental GPU Work view for the time and the bytes of GPU work, off by default (`-gpu-view`)
- Demangle C++ and Rust function names at ingest; `-no-demangle` / `NO_DEMANGLE` disables it
- Add experimental function names for native frames from debuginfod.elfutils.org, off by default (`-debuginfod`)
- Flame Graph view: scroll to the frames of deep stacks instead of cutting them off

## v0.3.0

- Support index based keys and values in ResourceAttributes
- Add virtual frames to group the flame graph by resource or sample attributes
- Sandwich view: merge all occurrences of the selected function in caller and callee graphs

## v0.2.0

- Update d3-flame-graph from 4.1.3 to 5.0.0
- Add Sandwich view

## v0.1.0

- Initial version.
