*****************************************************************
*  WRITE TO OPERATOR: PUT A NUMBER INTO A MESSAGE AND SHOW IT   *
*****************************************************************
TESTWTO  CSECT
         SAVE  (14,12)
         BASR  R12,0
         USING *,R12
         ST    R13,SAVEA+4
         LA    R13,SAVEA
         LA    R5,23               ARBITRARY VALUE FOR R5
         CVD   R5,NUMDEC
         UNPK  UNDEC,NUMDEC
         OI    UNDEC+7,X'F0'       MAKE THE SIGN A ZONE
         MVC   WTOLIST+21(8),UNDEC INTO THE TEXT OF THE MACRO
WTOLIST  WTO   'REG R5 VALUE XXXXXXXX'
         L     R13,SAVEA+4
         RETURN (14,12),RC=0       RETURN TO CALLER
         LTORG
SAVEA    DS    18F
NUMDEC   DS    D
UNDEC    DS    CL8
         YREGS
         END   TESTWTO
