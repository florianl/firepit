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
