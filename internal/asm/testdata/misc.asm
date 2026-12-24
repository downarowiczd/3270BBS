MISC     CSECT
         USING MISC,R15
         LA    R2,5
         LA    R3,TAB
LOOP     L     R4,0(R3)
         XDECO R4,OUT
         XPRNT OUT-1,13
         LA    R3,4(,R3)
         BCT   R2,LOOP
         MVC   BUF,=CL10'LITERAL'
         XPRNT BUF,10
         L     R5,=F'-77'
         XHEXO R5,HEX
         XPRNT HEX,8
         AP    PK1,PK2
         MVC   EDW,PAT
         ED    EDW,PK1
         XPRNT EDW,8
         XDUMP TAB,40
         LR    R6,R5
         LCR   R6,R6
         CR    R6,R5
         BH    HIGH
         XPRNT NO,3
HIGH     DS    0H
         XPRNT YES,4
         XDECI R7,NUMS
         XDECO R7,OUT
         XPRNT OUT-1,13
         BR    R14
         LTORG
TAB      DC    F'1',F'-2',2F'33',A(TAB)
         DC    C' '
OUT      DS    CL12
BUF      DC    CL10' '
HEX      DS    CL8
PK1      DC    PL3'12345'
PK2      DC    P'-45'
PAT      DC    X'4020206B202120'
EDW      DS    CL8
NO       DC    C'0NO'
YES      DC    C'1YES'
NUMS     DC    C'  -123 '
HW       DC    H'5',X'0F',B'1010',AL2(5),D'0'
LEN      EQU   *-TAB
         YREGS
         END   MISC
