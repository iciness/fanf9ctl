# PawnIO CPU temperature modules

These files are from the official [namazso/PawnIO.Modules](https://github.com/namazso/PawnIO.Modules) release **0.2.12**:

- `IntelMSR.bin` — Intel MSR reader (`ioctl_read_msr`)
- `AMDFamily17.bin` — AMD Family 17h+ SMN/MSR reader (`ioctl_read_msr`, `ioctl_read_smn`)
- `IntelMSR.p`, `AMDFamily17.p` — corresponding module sources (for LGPL compliance)
- `COPYING` — GNU Lesser General Public License 2.1

The binaries are embedded in `fanf9ctl.exe` and loaded through the PawnIO driver only when available.
PawnIO.Modules is licensed under LGPL-2.1-or-later; see `COPYING` and the upstream repository.
Release archive SHA-256: `09698897CE19B92F1043A2E322CFCF0B1FE823E0B576971B178A65244FB0AF9D`.
