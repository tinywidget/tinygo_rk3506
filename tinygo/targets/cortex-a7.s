// Startup for a Cortex-A7 without an operating system.
.syntax unified
.arch armv7-a
.fpu neon-vfpv4
.arm

.section .init
.global _start
_start:
    cpsid if
    // U-Boot's "go" leaves its caches and MMU on unless told otherwise. Our
    // load script turns the data cache off first (see README).
    mrc p15, 0, r0, c1, c0, 0       // SCTLR
    bic r0, r0, #(1 << 13)          // vectors from VBAR, not 0xFFFF0000
    bic r0, r0, #(1 << 30)          // take exceptions in ARM mode, not Thumb
    bic r0, r0, #(1 << 1)           // allow unaligned access, as the C library expects
    bic r0, r0, #(1 << 2)           // data cache off
    bic r0, r0, #1                  // MMU off
    mcr p15, 0, r0, c1, c0, 0
    isb
    mov r1, #0
    mcr p15, 0, r1, c8, c7, 0       // forget old address translations
    mcr p15, 0, r1, c7, c5, 0       // and old instructions
    dsb
    isb
    ldr r0, =vectors
    mcr p15, 0, r0, c12, c0, 0      // VBAR
    // A stack for each mode that an exception can switch to.
    ldr r1, =_exception_stack_top
    cps #0x11
    mov sp, r1
    cps #0x12
    mov sp, r1
    cps #0x17
    mov sp, r1
    cps #0x1b
    mov sp, r1
    cps #0x13
    mov sp, r1
    cps #0x1f                       // System mode for the program
    ldr sp, =_stack_top
    mrc p15, 0, r0, c1, c0, 2       // allow floating point
    orr r0, r0, #0xf00000
    mcr p15, 0, r0, c1, c0, 2
    isb
    mov r0, #0x40000000
    vmsr fpexc, r0
    bl mmu_on
    bl main
1:  b 1b

// mmu_on maps memory one to one in 1 MB sections and turns the caches on.
// Without this, atomic instructions (ldrex) fault: they need memory that is
// marked as normal, and with the MMU off all of it counts as device memory.
// Everything outside RAM and the devices faults when touched. That includes
// address 0, which catches nil pointers.
mmu_on:
    mov r11, lr
    ldr r0, =_page_table
    mov r1, #0
    mov r2, #4096
1:  str r1, [r0], #4
    subs r2, r2, #1
    bne 1b
    movw r3, #0x1c0e                // RAM: cached, shared, read/write
    movt r3, #1
    ldr r1, =_ram_start_mb
    ldr r2, =_ram_end_mb
    bl map
    movw r3, #0x0c16                // devices: uncached, never executed
    ldr r1, =_device_start_mb
    ldr r2, =_device_end_mb
    bl map
    mrc p15, 0, r0, c1, c0, 1       // ACTLR.SMP: needed for the caches
    tst r0, #(1 << 6)
    orreq r0, r0, #(1 << 6)
    mcreq p15, 0, r0, c1, c0, 1
    ldr r0, =_page_table
    orr r0, r0, #0x4a               // the CPU reads the table through the cache
    mcr p15, 0, r0, c2, c0, 0       // TTBR0
    mov r0, #0
    mcr p15, 0, r0, c2, c0, 2       // TTBCR: only TTBR0
    mov r0, #1
    mcr p15, 0, r0, c3, c0, 0       // DACR: check permissions
    dsb
    isb
    mov r0, #0
    mcr p15, 0, r0, c8, c7, 0       // TLBs
    mcr p15, 0, r0, c7, c5, 0       // instruction cache, branch predictor
    dsb
    isb
    mrc p15, 0, r0, c1, c0, 0
    bic r0, r0, #(1 << 28)          // plain memory type bits (no TEX remap)
    bic r0, r0, #(1 << 29)          // plain access bits
    orr r0, r0, #0x1800             // instruction cache, branch prediction
    orr r0, r0, #0x5                // data cache, MMU
    mcr p15, 0, r0, c1, c0, 0
    isb
    bx r11

// map marks the sections from r1 up to r2 (in MB) with the attributes in r3.
map:
    ldr r0, =_page_table
2:  orr r12, r3, r1, lsl #20
    str r12, [r0, r1, lsl #2]
    add r1, r1, #1
    cmp r1, r2
    blo 2b
    bx lr

.weak a7_irq
.section .text.vectors, "ax"
.balign 32
vectors:
    b _start
    b on_undef
    b on_svc
    b on_prefetch
    b on_data
    b .
    b on_irq
    b on_fiq

on_undef:
    mov r0, #1
    sub r1, lr, #4
    b dfault
on_svc:
    mov r0, #2
    sub r1, lr, #4
    b dfault
on_prefetch:
    mov r0, #3
    sub r1, lr, #4
    mrc p15, 0, r2, c6, c0, 2       // IFAR
    mrc p15, 0, r3, c5, c0, 1       // IFSR
    b report
on_data:
    mov r0, #4
    sub r1, lr, #8
    b dfault
on_irq:
    // a7_irq is in package irq. The registers that it may use are saved here,
    // also those for floating point, because copying memory uses them.
    sub lr, lr, #4
    push {r0-r3, r12, lr}
    vpush {d0-d7}
    vpush {d16-d31}
    vmrs r0, fpscr
    push {r0, r1}
    ldr r0, =a7_irq
    cmp r0, #0
    beq 1f
    blx r0
    pop {r0, r1}
    vmsr fpscr, r0
    vpop {d16-d31}
    vpop {d0-d7}
    clrex                           // what was interrupted may be an atomic operation
    ldmfd sp!, {r0-r3, r12, pc}^
1:  mov r0, #6                      // the program has no such package
    mov r1, #0
    b dfault
on_fiq:
    mov r0, #7
    sub r1, lr, #4
dfault:
    mrc p15, 0, r2, c6, c0, 0       // DFAR
    mrc p15, 0, r3, c5, c0, 0       // DFSR
report:
    bl a7_exception
    b .

.section .text.a7_cntpct, "ax"
.global a7_cntpct
.type a7_cntpct, %function
a7_cntpct:
    isb
    mrrc p15, 0, r0, r1, c14
    bx lr

.section .text.a7_irqoff, "ax"
.global a7_irqoff
.type a7_irqoff, %function
a7_irqoff:
    mrs r0, cpsr
    cpsid i
    bx lr

.section .text.a7_irqrestore, "ax"
.global a7_irqrestore
.type a7_irqrestore, %function
a7_irqrestore:
    msr cpsr_c, r0
    bx lr

.section .text.a7_irqon, "ax"
.global a7_irqon
.type a7_irqon, %function
a7_irqon:
    cpsie i
    bx lr

.section .text.a7_cpsr, "ax"
.global a7_cpsr
.type a7_cpsr, %function
a7_cpsr:
    mrs r0, cpsr
    bx lr

// a7_dcache_clean(start, end) writes cached data back to RAM, so that devices
// that read RAM by themselves see it.
.section .text.a7_dcache_clean, "ax"
.global a7_dcache_clean
.type a7_dcache_clean, %function
a7_dcache_clean:
    bic r0, r0, #63                 // cache lines are 64 bytes
1:  cmp r0, r1
    bhs 2f
    mcr p15, 0, r0, c7, c10, 1      // DCCMVAC
    add r0, r0, #64
    b 1b
2:  dsb
    bx lr

// a7_dcache_discard(start, end) drops cached data without writing it back, so
// that the next read comes from RAM. Whole lines go: start and end should be
// multiples of 64.
.section .text.a7_dcache_discard, "ax"
.global a7_dcache_discard
.type a7_dcache_discard, %function
a7_dcache_discard:
    bic r0, r0, #63
1:  cmp r0, r1
    bhs 2f
    mcr p15, 0, r0, c7, c6, 1       // DCIMVAC
    add r0, r0, #64
    b 1b
2:  dsb
    bx lr
