// Copyright (c) 2021 by library authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"math"
	"os"

	"github.com/davecgh/go-spew/spew"
	tcg "github.com/open-source-firmware/go-tcg-storage/pkg/core"
	"github.com/open-source-firmware/go-tcg-storage/pkg/core/method"
	"github.com/open-source-firmware/go-tcg-storage/pkg/core/table"
	"github.com/open-source-firmware/go-tcg-storage/pkg/core/uid"
	"github.com/open-source-firmware/go-tcg-storage/pkg/drive"
)

func TestComID(d drive.DriveIntf) tcg.ComID {
	comID, err := tcg.GetComID(d)
	if err != nil {
		log.Printf("Unable to auto-allocate ComID: %v", err)
		return tcg.ComIDInvalid
	}
	fmt.Printf("Allocated ComID 0x%08x\n", comID)
	valid, err := tcg.IsComIDValid(d, comID)
	if err != nil {
		log.Printf("Unable to validate allocated ComID: %v", err)
		return tcg.ComIDInvalid
	}
	if !valid {
		log.Println("Allocated ComID not valid")
		return tcg.ComIDInvalid
	}
	fmt.Println("ComID validated successfully")

	if err := tcg.StackReset(d, comID); err != nil {
		log.Printf("Unable to reset the synchronous protocol stack: %v", err)
		return tcg.ComIDInvalid
	}
	fmt.Println("Synchronous protocol stack reset successfully")
	return comID
}

// minComPacketSize minimum packet size defined by the TCG Storage standard
const minComPacketSize uint = 2048

// probeControlSession tries to establish a control session that can actually
// open a regular session. Some drives misbehave with the default options, so we
// try the following combinations in order and use the first one that works:
//
//	extended properties,         MaxComPacketSize = library default
//	extended properties,         MaxComPacketSize = TPer's own size
//	extended properties,         MaxComPacketSize = 2048 (spec minimum)
//	without extended properties, MaxComPacketSize = library default
//	without extended properties, MaxComPacketSize = TPer's own size
//	without extended properties, MaxComPacketSize = 2048 (spec minimum)
//
// Some drives reject the extended Properties call during NewControlSession(),
// and some faulty drives cannot cope with a host packet size larger than
// their own. A combination only counts as working once a test session could
// be opened with it.
func probeControlSession(d drive.DriveIntf, d0 *tcg.Level0Discovery, comID tcg.ComID) *tcg.ControlSession {
	// Query the TPer's own MaxComPacketSize up front. Advertise the spec
	// minimum, as any drive should accept that during the Properties exchange.
	// Fall back to the spec minimum if the TPer does not tell us.
	tperSize := minComPacketSize
	for _, extended := range []bool{true, false} {
		opts := []tcg.ControlSessionOpt{tcg.WithComID(comID), tcg.WithMaxComPacketSize(minComPacketSize)}
		if !extended {
			opts = append(opts, tcg.WithoutExtendedProperties())
		}
		cs, err := tcg.NewControlSession(d, d0, opts...)
		if err != nil {
			log.Printf("Querying TPer MaxComPacketSize failed (extended properties=%t): %v", extended, err)
			continue
		}
		fmt.Printf("TPer MaxComPacketSize: %d\n", cs.TPerProperties.MaxComPacketSize)
		// The spec minimum is 2048. Smaller values can also underflow the host
		// properties that NewControlSession derives from this size.
		tperSize = max(cs.TPerProperties.MaxComPacketSize, minComPacketSize)
		if err := cs.Close(); err != nil {
			log.Printf("Closing control session failed: %v", err)
		}
		break
	}

	for _, extended := range []bool{true, false} {
		for _, size := range []uint{tcg.DefaultMaxComPacketSize, tperSize, minComPacketSize} {
			desc := fmt.Sprintf("extended properties=%t, MaxComPacketSize=%d", extended, size)
			opts := []tcg.ControlSessionOpt{tcg.WithComID(comID), tcg.WithMaxComPacketSize(size)}
			if !extended {
				opts = append(opts, tcg.WithoutExtendedProperties())
			}

			cs, err := tcg.NewControlSession(d, d0, opts...)
			if err != nil {
				log.Printf("NewControlSession failed (%s): %v", desc, err)
				continue
			}

			// Verify the control session by opening and closing a real session.
			// This ensures the drive works with these options.
			s, err := cs.NewSession(uid.AdminSP)
			if err != nil {
				err = fmt.Errorf("opening test session: %w", err)
			} else if err = s.Close(); err != nil {
				err = fmt.Errorf("closing test session: %w", err)
			}
			if err != nil {
				log.Printf("Verifying control session failed (%s): %v", desc, err)
				if err := cs.Close(); err != nil {
					log.Printf("Closing control session failed: %v", err)
				}
				continue
			}
			fmt.Printf("Established working control session (%s)\n", desc)
			return cs
		}
	}

	return nil
}

func TestControlSession(d drive.DriveIntf, d0 *tcg.Level0Discovery, comID tcg.ComID) *tcg.ControlSession {
	if comID == tcg.ComIDInvalid {
		fmt.Println("Auto-allocation ComID test failed earlier, selecting first available base ComID")
		if d0.OpalV2 != nil {
			fmt.Println("Selecting OpalV2 ComID")
			comID = tcg.ComID(d0.OpalV2.BaseComID)
		} else if d0.PyriteV1 != nil {
			fmt.Println("Selecting PyriteV1 ComID")
			comID = tcg.ComID(d0.PyriteV1.BaseComID)
		} else if d0.PyriteV2 != nil {
			fmt.Println("Selecting PyriteV2 ComID")
			comID = tcg.ComID(d0.PyriteV2.BaseComID)
		} else if d0.Enterprise != nil {
			fmt.Println("Selecting Enterprise ComID")
			comID = tcg.ComID(d0.Enterprise.BaseComID)
		} else {
			log.Println("No supported feature found, giving up without a ComID ...")
			return nil
		}
	}
	fmt.Printf("Creating control session with ComID 0x%08x\n", comID)
	cs := probeControlSession(d, d0, comID)
	if cs == nil {
		log.Printf("Unable to establish a working control session for ComID 0x%08x", comID)
		return nil
	}
	fmt.Printf("Operating using protocol %q\n", cs.ProtocolLevel.String())
	fmt.Println("Negotiated TPerProperties:")
	spew.Dump(cs.TPerProperties)
	fmt.Println("Negotiated HostProperties:")
	spew.Dump(cs.HostProperties)
	// TODO: Move this to a test case instead
	if err := cs.Close(); err != nil {
		log.Printf("Test of ControlSession Close failed: %v", err)
	}
	return cs
}

// TestSessions opens as many Admin SP sessions as the TPer allows, then closes
// all of them again. It returns the number of sessions that could be opened.
func TestSessions(cs *tcg.ControlSession) int {
	var sessions []*tcg.Session
	// Try to open as many sessions as we can
	maxSessions := 10
	if cs.TPerProperties.MaxSessions != nil {
		maxSessions += int(*cs.TPerProperties.MaxSessions)
	}
	fmt.Printf("Trying to open %d session(s)\n", maxSessions)
	for i := 0; i < maxSessions; i++ {
		var s *tcg.Session
		var err error
		if i == 0 || cs.TPerProperties.MaxReadSessions == nil || *cs.TPerProperties.MaxReadSessions == 0 {
			s, err = cs.NewSession(uid.AdminSP)
		} else {
			s, err = cs.NewSession(uid.AdminSP, tcg.WithReadOnly())
		}
		if err == method.ErrMethodStatusNoSessionsAvailable || err == method.ErrMethodStatusSPBusy {
			break
		}
		if err != nil {
			log.Printf("s.NewSession (#%d) failed: %v", i, err)
			break
		}
		sessions = append(sessions, s)
		fmt.Printf("Session #%d (HSN=0x%x, TSN=0x%x) opened\n", i, s.HSN, s.TSN)
	}
	fmt.Printf("Opened %d session(s)\n", len(sessions))

	for i, s := range sessions {
		if err := s.Close(); err != nil {
			log.Printf("Session.Close (#%d) failed: %v", i, err)
			continue
		}
		fmt.Printf("Session #%d closed\n", i)
	}
	return len(sessions)
}

// mbrDumpSize is the number of bytes dumped per shadow MBR block
const mbrDumpSize = 256

// DumpMBRBlocks hex dumps a few blocks of the shadow MBR: the start, one
// across the first read chunk boundary, and the end. This exercises reads at
// different offsets and a read that is split into two chunks.
func DumpMBRBlocks(s *tcg.Session, mbi *table.MBRTableInfo) {
	chunk := uint32(mbi.SuggestBufferSize(s))
	buf := make([]byte, mbrDumpSize)
	for _, off := range []uint32{0, chunk - mbrDumpSize/2, mbi.Size - mbrDumpSize} {
		if _, err := table.MBR_ReadAt(s, mbi, buf, off); err != nil {
			log.Printf("table.MBR_ReadAt (offset %d) failed: %v", off, err)
			continue
		}
		fmt.Printf("MBR at offset %d:\n%s", off, hex.Dump(buf))
	}
}

// ReadMBRToFile reads length bytes of the shadow MBR at offset off into the
// file at path. A length of 0 reads up to the end of the MBR.
func ReadMBRToFile(s *tcg.Session, mbi *table.MBRTableInfo, path string, off, length uint32) error {
	if length == 0 && off < mbi.Size {
		length = mbi.Size - off
	}
	buf := make([]byte, length)
	if _, err := table.MBR_ReadAt(s, mbi, buf, off); err != nil {
		return err
	}
	return os.WriteFile(path, buf, 0o644)
}

// WriteMBRFromFile writes the file at path to the shadow MBR at offset off.
func WriteMBRFromFile(s *tcg.Session, mbi *table.MBRTableInfo, path string, off uint32) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return table.MBR_WriteAt(s, mbi, data, off)
}

func main() {
	mbrRead := flag.String("mbr-read", "", "read a range of the shadow MBR into `file`")
	mbrWrite := flag.String("mbr-write", "", "write `file` to the shadow MBR")
	mbrOffset := flag.Uint("mbr-offset", 0, "offset in bytes of the shadow MBR range")
	mbrLength := flag.Uint("mbr-length", 0, "length in bytes of the range to read, 0 reads to the end of the MBR")
	flag.Usage = func() {
		_, _ = fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s [flags] <drive>\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 || *mbrOffset > math.MaxUint32 || *mbrLength > math.MaxUint32 {
		flag.Usage()
		os.Exit(2)
	}

	spew.Config.Indent = "  "

	core, err := tcg.NewCore(flag.Arg(0))
	if err != nil {
		log.Fatalf("core.Open: %v", err)
	}
	defer func() {
		if err := core.Close(); err != nil {
			log.Println(err)
		}
	}()

	fmt.Println("===> DRIVE SECURITY INFORMATION")
	fmt.Printf("Drive identity: %s\n", core.Identity)
	spl, err := drive.SecurityProtocols(core.DriveIntf)
	if err != nil {
		log.Printf("drive.SecurityProtocols: %v", err)
	} else {
		fmt.Printf("SecurityProtocols: %+v\n", spl)
	}
	crt, err := drive.Certificate(core.DriveIntf)
	if err != nil {
		log.Printf("drive.Certificate: %v", err)
	}
	fmt.Println("Drive certificate:")
	spew.Dump(crt)
	fmt.Println()

	fmt.Println("===> TCG AUTO ComID SELF-TEST")
	comID := TestComID(core.DriveIntf)
	fmt.Println()

	fmt.Println("===> TCG FEATURE DISCOVERY")
	spew.Dump(core.Level0Discovery)
	fmt.Println()

	fmt.Println("===> TCG ADMIN SP SESSION")

	cs := TestControlSession(core.DriveIntf, core.Level0Discovery, comID)
	if cs == nil {
		log.Println("No control session, unable to continue")
		return
	}
	defer func() {
		if err := cs.Close(); err != nil {
			log.Printf("Closing control session failed: %v", err)
		}
	}()

	if TestSessions(cs) == 0 {
		log.Println("No session, unable to continue")
		return
	}

	// Open a clean session. Some drives seem to have issues with the previous attempt to open additional sessions
	s, err := cs.NewSession(uid.AdminSP)
	if err != nil {
		log.Printf("Could not open Admin SP session: %v", err)
		return
	}

	msidPin, err := table.Admin_C_PIN_MSID_GetPIN(s)
	if err != nil {
		log.Printf("table.Admin_C_PIN_MSID_GetPIN failed: %v", err)
		msidPin = nil
	} else {
		fmt.Printf("MSID PIN:\n%s", hex.Dump(msidPin))
	}

	rand, err := table.ThisSP_Random(s, 8)
	if err != nil {
		log.Printf("table.ThisSP_Random failed: %v", err)
	} else {
		fmt.Printf("Generated random numbers: %v\n", rand)
	}

	tperInfo, err := table.Admin_TPerInfo(s)
	if err != nil {
		log.Printf("table.Admin_TPerInfo failed: %v", err)
	} else {
		fmt.Println("TPerInfo table:")
		spew.Dump(tperInfo)
	}

	llcs, err := table.Admin_SP_GetLifeCycleState(s, uid.LockingSP)
	if err != nil {
		log.Printf("table.Admin_SP_GetLifeCycleState failed: %v", err)
		llcs = -1
	} else {
		fmt.Printf("Life cycle state on Locking SP: %d\n", llcs)
	}

	msidOk := false
	if msidPin != nil {
		if err := table.ThisSP_Authenticate(s, uid.AuthoritySID, msidPin); err != nil {
			log.Printf("table.ThisSP_Authenticate (SID) failed: %v", err)
		} else {
			fmt.Println("Successfully authenticated as Admin SID")
			msidOk = true
		}
		if llcs == 8 /* Manufactured-Inactive */ && os.Getenv("TCGSDIAG_ACTIVATE") != "" {
			mc := method.NewMethodCall(uid.InvokingID(uid.LockingSP), uid.MethodIDActivate, s.MethodFlags)
			if _, err := s.ExecuteMethod(mc); err != nil {
				log.Printf("LockingSP.Activate failed: %v", err)
			} else {
				fmt.Println("Locking SP activated")
				llcs = 9
			}
		}
	}

	psidPin := os.Getenv("TCGSDIAG_PSID")
	if psidPin != "" {
		if err := table.ThisSP_Authenticate(s, uid.AuthorityPSID, []byte(psidPin)); err != nil {
			log.Printf("table.ThisSP_Authenticate (PSID) failed: %v", err)
		} else {
			fmt.Println("Successfully authenticated as PSID SID")
		}
	}

	fmt.Println("Admin SP testing done")
	if err := s.Close(); err != nil {
		log.Printf("Closing Admin SP session failed: %v", err)
	}

	fmt.Println()
	fmt.Println("===> TCG LOCKING SP SESSION")
	if !msidOk {
		fmt.Println("SID is changed from MSID, will not continue")
		return
	}

	if llcs == 8 /* Manufactured-Inactive */ {
		fmt.Println("Locking SP not activated")
		return
	}

	auth := [8]byte{}
	username := ""
	if cs.ProtocolLevel == tcg.ProtocolLevelEnterprise {
		s, err = cs.NewSession(uid.EnterpriseLockingSP)
		copy(auth[:], []byte{0x00, 0x00, 0x00, 0x09, 0x00, 0x00, 0x80, 0x01}) // BandMaster0
		username = "BandMaster0"
	} else {
		s, err = cs.NewSession(uid.LockingSP)
		if os.Getenv("TCGSDIAG_AS_USER") == "" {
			copy(auth[:], []byte{0x00, 0x00, 0x00, 0x09, 0x00, 0x01, 0x00, 0x01}) // Admin1
			username = "Admin1"
		} else {
			copy(auth[:], []byte{0x00, 0x00, 0x00, 0x09, 0x00, 0x03, 0x00, 0x01}) // User1
			username = "User1"
		}
	}
	if err != nil {
		log.Printf("Could not open Locking SP session: %v", err)
		return
	}
	defer func() {
		if err := s.Close(); err != nil {
			log.Printf("Closing Locking SP session failed: %v", err)
		}
	}()
	if err := table.ThisSP_Authenticate(s, auth, msidPin); err != nil {
		log.Printf("table.ThisSP_Authenticate (Locking SP, %s) failed: %v", username, err)
		return
	} else {
		fmt.Printf("Successfully authenticated as %s\n", username)
	}

	lockinfo, err := table.LockingInfo(s)
	if err != nil {
		log.Printf("Locking SP LockingInfo failed: %v", err)
	} else {
		fmt.Println("Locking SP LockingInfo:")
		spew.Dump(lockinfo)
	}

	locksec, err := table.LockingSecretProtect(s)
	if err != nil {
		log.Printf("Locking SP LockingSecretProtect failed: %v", err)
	} else {
		fmt.Println("Locking SP LockingSecretProtect:")
		spew.Dump(locksec)
	}

	mbi, err := table.MBR_TableInfo(s)
	if err != nil {
		log.Printf("Locking SP MBRTableInfo failed: %v", err)
	} else {
		fmt.Println("Locking SP MBRTableInfo:")
		spew.Dump(mbi)

		// Write first, so that a read of the same range shows the result
		if *mbrWrite != "" {
			if n, err := WriteMBRFromFile(s, mbi, *mbrWrite, uint32(*mbrOffset)); err != nil {
				log.Printf("Writing %s to the MBR failed: %v", *mbrWrite, err)
			} else {
				fmt.Printf("Wrote %d bytes from %s to the MBR at offset %d\n", n, *mbrWrite, *mbrOffset)
			}
		}

		DumpMBRBlocks(s, mbi)

		if *mbrRead != "" {
			if err := ReadMBRToFile(s, mbi, *mbrRead, uint32(*mbrOffset), uint32(*mbrLength)); err != nil {
				log.Printf("Reading the MBR into %s failed: %v", *mbrRead, err)
			} else {
				fmt.Printf("Read the MBR at offset %d into %s\n", *mbrOffset, *mbrRead)
			}
		}
	}

	lockList, err := table.Locking_Enumerate(s)
	var errSpew error
	if err != nil {
		log.Printf("table.Locking_Enumerate failed: %v", err)
	} else {
		fmt.Println("Locking regions:")
		for _, luid := range lockList {
			lr, err := table.Locking_Get(s, luid)
			if err != nil {
				_, errSpew = spew.Printf("Region %v: <UNKNOWN> (%v)\n", hex.EncodeToString(luid[:]), err)
			} else {
				_, errSpew = spew.Printf("Region %v: %+v\n", hex.EncodeToString(luid[:]), lr)
			}
		}
	}
	if errSpew != nil {
		log.Println(errSpew)
	}
}
