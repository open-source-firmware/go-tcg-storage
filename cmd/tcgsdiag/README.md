## tcgsdiag

**TCG** **S**torage **Diag**nostics tool.

Pass it a drive and it will try its best to dump interesting information about your drive.

```
tcgsdiag [flags] <drive>
```

It will not change anything unless you set special `TCGSDIAG_*` environment variables or pass `-mbr-write`.

### Shadow MBR

If it can authenticate to the Locking SP, it dumps a few blocks of the shadow MBR. These flags read or write a range of it:

- `-mbr-read file`: read a range of the shadow MBR into `file`.
- `-mbr-write file`: write `file` to the shadow MBR. The offset and the file size must be multiples of the MBR's `MandatoryWriteGranularity`.
- `-mbr-offset n`: offset in bytes of the range, 0 by default.
- `-mbr-length n`: length in bytes of the range to read. 0, the default, reads to the end of the MBR.

When both `-mbr-write` and `-mbr-read` are given, the write happens first.
