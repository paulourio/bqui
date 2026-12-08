//go:build amd64

#include "textflag.h"

// func indexNonASCIIAVX2(s string) int
// Precondition: len(s) >= 32.
TEXT ·indexNonASCIIAVX2(SB), NOSPLIT, $0-24
	MOVQ s_base+0(FP), SI
	MOVQ s_len+8(FP), CX
	MOVQ SI, R8
	LEAQ (SI)(CX*1), DI

	CMPQ CX, $64
	JB   tail32
	LEAQ -64(DI), R9

loop64:
	VMOVDQU   (SI), Y0
	VMOVDQU   32(SI), Y1
	VPOR      Y0, Y1, Y2
	VPMOVMSKB Y2, AX
	TESTL     AX, AX
	JNZ       found64
	ADDQ      $64, SI
	CMPQ      SI, R9
	JBE       loop64

tail32:
	LEAQ -32(DI), R9
	CMPQ SI, R9
	JA   last32
	VMOVDQU   (SI), Y0
	VPMOVMSKB Y0, AX
	TESTL     AX, AX
	JNZ       found
	ADDQ      $32, SI

last32:
	CMPQ      SI, DI
	JAE       notfound
	MOVQ      R9, SI
	VMOVDQU   (SI), Y0
	VPMOVMSKB Y0, AX
	TESTL     AX, AX
	JNZ       found

notfound:
	MOVQ $-1, ret+16(FP)
	VZEROUPPER
	RET

found64:
	VPMOVMSKB Y0, AX
	TESTL     AX, AX
	JNZ       found
	ADDQ      $32, SI
	VPMOVMSKB Y1, AX

found:
	BSFL AX, AX
	SUBQ R8, SI
	ADDQ SI, AX
	MOVQ AX, ret+16(FP)
	VZEROUPPER
	RET

// func indexNonASCIISSE2(s string) int
// Precondition: len(s) >= 16.
TEXT ·indexNonASCIISSE2(SB), NOSPLIT, $0-24
	MOVQ s_base+0(FP), SI
	MOVQ s_len+8(FP), CX
	MOVQ SI, R8
	LEAQ (SI)(CX*1), DI

	CMPQ CX, $32
	JB   tail16
	LEAQ -32(DI), R9

loop32:
	MOVOU    (SI), X0
	MOVOU    16(SI), X1
	MOVO     X0, X2
	POR      X1, X2
	PMOVMSKB X2, AX
	TESTL    AX, AX
	JNZ      found32
	ADDQ     $32, SI
	CMPQ     SI, R9
	JBE      loop32

tail16:
	LEAQ     -16(DI), R9
	CMPQ     SI, R9
	JA       last16
	MOVOU    (SI), X0
	PMOVMSKB X0, AX
	TESTL    AX, AX
	JNZ      found
	ADDQ     $16, SI

last16:
	CMPQ     SI, DI
	JAE      notfound
	MOVQ     R9, SI
	MOVOU    (SI), X0
	PMOVMSKB X0, AX
	TESTL    AX, AX
	JNZ      found

notfound:
	MOVQ $-1, ret+16(FP)
	RET

found32:
	PMOVMSKB X0, AX
	TESTL    AX, AX
	JNZ      found
	ADDQ     $16, SI
	PMOVMSKB X1, AX

found:
	BSFL AX, AX
	SUBQ R8, SI
	ADDQ SI, AX
	MOVQ AX, ret+16(FP)
	RET

// func indexAnchorAVX2(s string, anchorLo, caseMask, hiMask byte) int
// Precondition: len(s) >= 32.
TEXT ·indexAnchorAVX2(SB), NOSPLIT, $0-32
	MOVQ    s_base+0(FP), SI
	MOVQ    s_len+8(FP), CX
	MOVQ    SI, R8
	LEAQ    (SI)(CX*1), DI
	LEAQ    -32(DI), R9

	MOVBLZX      anchorLo+16(FP), AX
	MOVD         AX, X0
	VPBROADCASTB X0, Y0

	MOVBLZX      caseMask+17(FP), AX
	MOVD         AX, X1
	VPBROADCASTB X1, Y1

	MOVBLZX hiMask+18(FP), R10
	TESTL   R10, R10
	JNZ     loop_hi

loop_ascii:
	VMOVDQU   (SI), Y2
	VPOR      Y1, Y2, Y3
	VPCMPEQB  Y0, Y3, Y3
	VPMOVMSKB Y3, AX
	TESTL     AX, AX
	JNZ       found
	ADDQ      $32, SI
	CMPQ      SI, R9
	JBE       loop_ascii

	CMPQ      SI, DI
	JAE       notfound
	MOVQ      R9, SI
	VMOVDQU   (SI), Y2
	VPOR      Y1, Y2, Y3
	VPCMPEQB  Y0, Y3, Y3
	VPMOVMSKB Y3, AX
	TESTL     AX, AX
	JNZ       found
	JMP       notfound

loop_hi:
	VMOVDQU   (SI), Y2
	VPMOVMSKB Y2, DX
	VPOR      Y1, Y2, Y3
	VPCMPEQB  Y0, Y3, Y3
	VPMOVMSKB Y3, AX
	ORL       DX, AX
	TESTL     AX, AX
	JNZ       found
	ADDQ      $32, SI
	CMPQ      SI, R9
	JBE       loop_hi

	CMPQ      SI, DI
	JAE       notfound
	MOVQ      R9, SI
	VMOVDQU   (SI), Y2
	VPMOVMSKB Y2, DX
	VPOR      Y1, Y2, Y3
	VPCMPEQB  Y0, Y3, Y3
	VPMOVMSKB Y3, AX
	ORL       DX, AX
	TESTL     AX, AX
	JNZ       found

notfound:
	MOVQ $-1, ret+24(FP)
	VZEROUPPER
	RET

found:
	BSFL AX, AX
	SUBQ R8, SI
	ADDQ SI, AX
	MOVQ AX, ret+24(FP)
	VZEROUPPER
	RET

// func indexAnchorSSE2(s string, anchorLo, caseMask, hiMask byte) int
// Precondition: len(s) >= 16.
TEXT ·indexAnchorSSE2(SB), NOSPLIT, $0-32
	MOVQ s_base+0(FP), SI
	MOVQ s_len+8(FP), CX
	MOVQ SI, R8
	LEAQ (SI)(CX*1), DI
	LEAQ -16(DI), R9

	MOVQ       $0x0101010101010101, R11
	MOVBLZX    anchorLo+16(FP), AX
	IMULQ      R11, AX
	MOVQ       AX, X0
	PUNPCKLQDQ X0, X0

	MOVBLZX    caseMask+17(FP), AX
	IMULQ      R11, AX
	MOVQ       AX, X1
	PUNPCKLQDQ X1, X1

	MOVBLZX hiMask+18(FP), R10
	TESTL   R10, R10
	JNZ     loop_hi

loop_ascii:
	MOVOU    (SI), X2
	POR      X1, X2
	PCMPEQB  X0, X2
	PMOVMSKB X2, AX
	TESTL    AX, AX
	JNZ      found
	ADDQ     $16, SI
	CMPQ     SI, R9
	JBE      loop_ascii

	CMPQ     SI, DI
	JAE      notfound
	MOVQ     R9, SI
	MOVOU    (SI), X2
	POR      X1, X2
	PCMPEQB  X0, X2
	PMOVMSKB X2, AX
	TESTL    AX, AX
	JNZ      found
	JMP      notfound

loop_hi:
	MOVOU    (SI), X2
	PMOVMSKB X2, DX
	POR      X1, X2
	PCMPEQB  X0, X2
	PMOVMSKB X2, AX
	ORL      DX, AX
	TESTL    AX, AX
	JNZ      found
	ADDQ     $16, SI
	CMPQ     SI, R9
	JBE      loop_hi

	CMPQ     SI, DI
	JAE      notfound
	MOVQ     R9, SI
	MOVOU    (SI), X2
	PMOVMSKB X2, DX
	POR      X1, X2
	PCMPEQB  X0, X2
	PMOVMSKB X2, AX
	ORL      DX, AX
	TESTL    AX, AX
	JNZ      found

notfound:
	MOVQ $-1, ret+24(FP)
	RET

found:
	BSFL AX, AX
	SUBQ R8, SI
	ADDQ SI, AX
	MOVQ AX, ret+24(FP)
	RET

// func indexAnchorPairAVX2(s string, lo0, mask0, lo1, mask1, hiMask byte, gap int) int
// Precondition: len(s) - gap >= 32, gap >= 1.
TEXT ·indexAnchorPairAVX2(SB), NOSPLIT, $0-40
	MOVQ s_base+0(FP), SI
	MOVQ s_len+8(FP), CX
	MOVQ gap+24(FP), R8
	SUBQ R8, CX
	MOVQ SI, R11
	LEAQ (SI)(CX*1), DI
	LEAQ -32(DI), R9

	MOVBLZX      lo0+16(FP), AX
	MOVD         AX, X0
	VPBROADCASTB X0, Y0

	MOVBLZX      mask0+17(FP), AX
	MOVD         AX, X1
	VPBROADCASTB X1, Y1

	MOVBLZX      lo1+18(FP), AX
	MOVD         AX, X2
	VPBROADCASTB X2, Y2

	MOVBLZX      mask1+19(FP), AX
	MOVD         AX, X3
	VPBROADCASTB X3, Y3

	MOVBLZX hiMask+20(FP), R10
	TESTL   R10, R10
	JNZ     loop_hi

loop_ascii:
	VMOVDQU   (SI), Y4
	VMOVDQU   (SI)(R8*1), Y5
	VPOR      Y1, Y4, Y6
	VPOR      Y3, Y5, Y7
	VPCMPEQB  Y0, Y6, Y6
	VPCMPEQB  Y2, Y7, Y7
	VPAND     Y6, Y7, Y6
	VPMOVMSKB Y6, AX
	TESTL     AX, AX
	JNZ       found
	ADDQ      $32, SI
	CMPQ      SI, R9
	JBE       loop_ascii

	CMPQ      SI, DI
	JAE       notfound
	MOVQ      R9, SI
	VMOVDQU   (SI), Y4
	VMOVDQU   (SI)(R8*1), Y5
	VPOR      Y1, Y4, Y6
	VPOR      Y3, Y5, Y7
	VPCMPEQB  Y0, Y6, Y6
	VPCMPEQB  Y2, Y7, Y7
	VPAND     Y6, Y7, Y6
	VPMOVMSKB Y6, AX
	TESTL     AX, AX
	JNZ       found
	JMP       notfound

loop_hi:
	VMOVDQU   (SI), Y4
	VMOVDQU   (SI)(R8*1), Y5
	VPMOVMSKB Y4, DX
	VPOR      Y1, Y4, Y6
	VPOR      Y3, Y5, Y7
	VPCMPEQB  Y0, Y6, Y6
	VPCMPEQB  Y2, Y7, Y7
	VPAND     Y6, Y7, Y6
	VPMOVMSKB Y6, AX
	ORL       DX, AX
	TESTL     AX, AX
	JNZ       found
	ADDQ      $32, SI
	CMPQ      SI, R9
	JBE       loop_hi

	CMPQ      SI, DI
	JAE       notfound
	MOVQ      R9, SI
	VMOVDQU   (SI), Y4
	VMOVDQU   (SI)(R8*1), Y5
	VPMOVMSKB Y4, DX
	VPOR      Y1, Y4, Y6
	VPOR      Y3, Y5, Y7
	VPCMPEQB  Y0, Y6, Y6
	VPCMPEQB  Y2, Y7, Y7
	VPAND     Y6, Y7, Y6
	VPMOVMSKB Y6, AX
	ORL       DX, AX
	TESTL     AX, AX
	JNZ       found

notfound:
	MOVQ $-1, ret+32(FP)
	VZEROUPPER
	RET

found:
	BSFL AX, AX
	SUBQ R11, SI
	ADDQ SI, AX
	MOVQ AX, ret+32(FP)
	VZEROUPPER
	RET

// func indexAnchorPairSSE2(s string, lo0, mask0, lo1, mask1, hiMask byte, gap int) int
// Precondition: len(s) - gap >= 16, gap >= 1.
TEXT ·indexAnchorPairSSE2(SB), NOSPLIT, $0-40
	MOVQ s_base+0(FP), SI
	MOVQ s_len+8(FP), CX
	MOVQ gap+24(FP), R8
	SUBQ R8, CX
	MOVQ SI, R11
	LEAQ (SI)(CX*1), DI
	LEAQ -16(DI), R9

	MOVQ       $0x0101010101010101, R12
	MOVBLZX    lo0+16(FP), AX
	IMULQ      R12, AX
	MOVQ       AX, X0
	PUNPCKLQDQ X0, X0

	MOVBLZX    mask0+17(FP), AX
	IMULQ      R12, AX
	MOVQ       AX, X1
	PUNPCKLQDQ X1, X1

	MOVBLZX    lo1+18(FP), AX
	IMULQ      R12, AX
	MOVQ       AX, X2
	PUNPCKLQDQ X2, X2

	MOVBLZX    mask1+19(FP), AX
	IMULQ      R12, AX
	MOVQ       AX, X3
	PUNPCKLQDQ X3, X3

	MOVBLZX hiMask+20(FP), R10
	TESTL   R10, R10
	JNZ     loop_hi

loop_ascii:
	MOVOU    (SI), X4
	MOVOU    (SI)(R8*1), X5
	POR      X1, X4
	POR      X3, X5
	PCMPEQB  X0, X4
	PCMPEQB  X2, X5
	PAND     X5, X4
	PMOVMSKB X4, AX
	TESTL    AX, AX
	JNZ      found
	ADDQ     $16, SI
	CMPQ     SI, R9
	JBE      loop_ascii

	CMPQ     SI, DI
	JAE      notfound
	MOVQ     R9, SI
	MOVOU    (SI), X4
	MOVOU    (SI)(R8*1), X5
	POR      X1, X4
	POR      X3, X5
	PCMPEQB  X0, X4
	PCMPEQB  X2, X5
	PAND     X5, X4
	PMOVMSKB X4, AX
	TESTL    AX, AX
	JNZ      found
	JMP      notfound

loop_hi:
	MOVOU    (SI), X4
	MOVOU    (SI)(R8*1), X5
	PMOVMSKB X4, DX
	POR      X1, X4
	POR      X3, X5
	PCMPEQB  X0, X4
	PCMPEQB  X2, X5
	PAND     X5, X4
	PMOVMSKB X4, AX
	ORL      DX, AX
	TESTL    AX, AX
	JNZ      found
	ADDQ     $16, SI
	CMPQ     SI, R9
	JBE      loop_hi

	CMPQ     SI, DI
	JAE      notfound
	MOVQ     R9, SI
	MOVOU    (SI), X4
	MOVOU    (SI)(R8*1), X5
	PMOVMSKB X4, DX
	POR      X1, X4
	POR      X3, X5
	PCMPEQB  X0, X4
	PCMPEQB  X2, X5
	PAND     X5, X4
	PMOVMSKB X4, AX
	ORL      DX, AX
	TESTL    AX, AX
	JNZ      found

notfound:
	MOVQ $-1, ret+32(FP)
	RET

found:
	BSFL AX, AX
	SUBQ R11, SI
	ADDQ SI, AX
	MOVQ AX, ret+32(FP)
	RET
