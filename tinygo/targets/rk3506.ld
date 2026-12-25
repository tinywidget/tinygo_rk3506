/* RK3506: loaded at U-Boot's kernel_addr_r. The heap is 64 MB for now; U-Boot itself sits near the top of RAM. */
ENTRY(_start)
SECTIONS
{
  . = 0x02080000;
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
  _heap_end = 0x06080000;
  _globals_start = _sdata;
  _globals_end = _ebss;
  /* What the MMU maps, in MB; see cortex-a7.s. */
  _ram_start_mb = 0x1;
  _ram_end_mb = 0x200;
  _device_start_mb = 0xFF0;
  _device_end_mb = 0x1000;
}
