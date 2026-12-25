/* QEMU's virt machine: RAM starts at 0x40000000. */
ENTRY(_start)
SECTIONS
{
  . = 0x40100000;
  .text : { KEEP(*(.init)) *(.text .text.*) *(.rodata .rodata.*) . = ALIGN(8); }
  .ARM.exidx : { *(.ARM.exidx*) *(.ARM.extab*) }
  .data : { . = ALIGN(8); _sdata = .; *(.data .data.*) . = ALIGN(8); _edata = .; }
  .bss (NOLOAD) : { . = ALIGN(8); _sbss = .; *(.bss .bss.* COMMON) . = ALIGN(8); _ebss = .; }
  .page_table (NOLOAD) : { . = ALIGN(16K); _page_table = .; . += 16K; }
  .stack (NOLOAD) : {
    . = ALIGN(8); . += 4K; _exception_stack_top = .;
    . += 64K; _stack_top = .;
  }
  _heap_start = .;
  _heap_end = 0x44000000;
  _globals_start = _sdata;
  _globals_end = _ebss;
  /* What the MMU maps, in MB; see cortex-a7.s. */
  _ram_start_mb = 0x400;
  _ram_end_mb = 0x480;
  _device_start_mb = 0x80;
  _device_end_mb = 0x100;
}
