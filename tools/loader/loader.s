// Receives a program over UART0, checks it, and starts it with caches off.
// U-Boot has the UART set up. Uses no stack and no memory of its own.
//
// Sends "RDY1". Expects, little endian: address, length, sum of all bytes,
// then the bytes. Sends "OK" and jumps to address, or sends "BAD".
.syntax unified
.arch armv7-a
.global _start
.thumb
_start:
    bx pc                          // U-Boot's "go" enters in Thumb mode:
    nop                            // this continues below in ARM mode
.arm
start_arm:
    cpsid if
    movw r11, #0x0000
    movt r11, #0xff0a              // UART0
    mov r0, #'R'
    bl put
    mov r0, #'D'
    bl put
    mov r0, #'Y'
    bl put
    mov r0, #'1'
    bl put
    bl word
    mov r8, r4                     // address
    bl word
    mov r9, r4                     // length
    bl word
    mov r10, r4                    // sum
    mov r5, r8
    add r6, r8, r9
    mov r7, #0
1:  cmp r5, r6
    beq 2f
    bl get
    strb r0, [r5], #1
    add r7, r7, r0
    b 1b
2:  cmp r7, r10
    beq good
    mov r0, #'B'
    bl put
    mov r0, #'A'
    bl put
    mov r0, #'D'
    bl put
    b start_arm
good:
    mov r0, #'O'
    bl put
    mov r0, #'K'
    bl put
    // Data cache off, then write back both cache levels by set and way.
    mrc p15, 0, r0, c1, c0, 0
    bic r0, r0, #(1 << 2)
    mcr p15, 0, r0, c1, c0, 0
    isb
    dsb
    mov r10, #0                    // level 0 = L1, 2 = L2 (level << 1)
3:  mcr p15, 2, r10, c0, c0, 0     // CSSELR
    isb
    mrc p15, 1, r1, c0, c0, 0      // CCSIDR
    and r2, r1, #7
    add r2, r2, #4                 // log2(line size in bytes)
    ubfx r3, r1, #3, #10           // ways - 1
    ubfx r4, r1, #13, #15          // sets - 1
    clz r5, r3                     // where the way number goes
4:  mov r6, r3
5:  lsl r0, r6, r5
    orr r0, r0, r4, lsl r2
    orr r0, r0, r10
    mcr p15, 0, r0, c7, c14, 2     // DCCISW
    subs r6, r6, #1
    bge 5b
    subs r4, r4, #1
    bge 4b
    add r10, r10, #2
    cmp r10, #4
    blt 3b
    dsb
    mrc p15, 0, r0, c1, c0, 0
    bic r0, r0, #1                 // MMU off
    mcr p15, 0, r0, c1, c0, 0
    isb
    mov r0, #0
    mcr p15, 0, r0, c8, c7, 0      // TLBs
    mcr p15, 0, r0, c7, c5, 0      // instruction cache
    dsb
    isb
    bx r8

put:                               // send r0
    ldr r1, [r11, #0x14]
    tst r1, #0x20
    beq put
    str r0, [r11]
    bx lr
get:                               // receive into r0
    ldr r1, [r11, #0x14]
    tst r1, #1
    beq get
    ldr r0, [r11]
    and r0, r0, #0xff
    bx lr
word:                              // receive 32 bits into r4
    mov r12, lr
    bl get
    mov r4, r0
    bl get
    orr r4, r4, r0, lsl #8
    bl get
    orr r4, r4, r0, lsl #16
    bl get
    orr r4, r4, r0, lsl #24
    bx r12
