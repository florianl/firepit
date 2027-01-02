# Experimental Features

This document lists the experimental features of firepit. Their design is not final. Thus they are off by default, and a new version can change or remove them.

## GPU Work View

To show the GPU Work view, set `-gpu-view` or `GPU_VIEW=true`. For example: `make docker-run ARGS="-gpu-view"`.

The GPU Work view shows the GPU work of the `gpu_<kind>_time` and `gpu_<kind>_bytes` profiles. The table on the left lists the GPU work. With *Group by: Base name*, the instances of one C++ template are one row.

If you do not select a row, the right side shows the call paths of all GPU work. Select a row to see only the call paths of that work. Then, a small flame graph below the call paths shows where the selected work is in the total. Click a frame there to limit the table to the work below that frame.

*Measure* selects the value that gives the order of the table and the width of the frames:

| Measure | Value | Profiles |
|---------|-------|----------|
| GPU time | The time of the GPU work. | All `gpu_<kind>_time` profiles. |
| Data moved | The bytes that the copy operations, the fill operations and unified memory moved. | `gpu_mem_bytes` and `gpu_uvm_bytes`. |
| Allocated | The bytes that the application allocated. This is not the memory that is in use. | `gpu_alloc_bytes`. |

The *Calls* and *Mean* columns show only if a `gpu_<kind>_*` profile with the unit `count` gives the calls of the same stacks.

## Native symbols from debuginfod

To get the function names of native frames, set `-debuginfod` or `DEBUGINFOD=true`. For example: `make docker-run ARGS="-debuginfod"`.

A profiler sends a native frame as an address if the executable has no symbols. firepit then shows the frame as `[0x...]`. With this feature, firepit sends the GNU build ID of the executable to `https://debuginfod.elfutils.org` and gets the symbol table. The executable is not necessary. firepit then adds the function names to the profiles.

Limits:

- The server knows only the packages of Linux distributions. Other executables keep their addresses.
- firepit does not wait for the server. A profile shows addresses until the answer arrives. Then firepit adds the names to the stored profiles also.
- An answer takes seconds, and firepit asks for four executables at a time. On a host with many executables, the first names show after some minutes.
- The server gives an error for very large executables. firepit asks again after five minutes.
- There are no inlined functions, file names or line numbers.
- The executable must be a 64-bit little-endian ELF file with a GNU build ID.

The `firepit_debuginfod_*` [metrics](cmd/firepit/README.md#observing-firepit) show the answers of the server.

The build IDs show the server which software you use. Do not set this flag if that is a problem.
