package sbctl

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBackupVerificationRecordsOnlyMatchingRecoveredSnapshot(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	s := c.Settings
	Traffic{s.TrafficDB, s.TrafficSnapshot}.Initialize()
	parent := t.TempDir()
	before := controllerBackup(s, parent, 0)
	after := controllerBackup(s, parent, 0)
	get := func() backupVerificationReceipt {
		t.Helper()
		receipt, err := lastVerifiedRecoveryPoint(parent, c.Vault)
		if err != nil {
			t.Fatalf("last recovery check: %v", err)
		}
		return receipt
	}
	if get().VerifiedAt != "" {
		t.Fatal("creating a backup does not verify recovery")
	}

	dest := filepath.Join(t.TempDir(), "isolated")
	proof := verifyControllerBackup(after, dest, s.KeyFile)
	if get().VerifiedAt != "" {
		t.Fatal("isolated verify must not write to backup volume")
	}
	expectFault(t, "BACKUP_INVALID", func() {
		recordBackupVerification(parent, filepath.Base(before), proof, 0, c.Vault)
	})
	expectFault(t, "BACKUP_INVALID", func() {
		recordBackupVerification(parent, "../other", proof, 0, c.Vault)
	})
	if old := get(); old.VerifiedAt != "" {
		t.Fatal("mismatched proof changed the last verified point")
	}
	if !recordBackupVerification(parent, filepath.Base(after), proof, 0, c.Vault) {
		t.Fatal("could not record successful isolated restore")
	}
	manifest, _ := readBackupManifest(after, c.Vault)
	got := get()
	if got.BackupAt != manifest.CreatedAt || got.VerifiedAt < got.BackupAt || got.DurationMillis < 0 {
		t.Fatalf("unexpected receipt: %+v", got)
	}
	info, err := os.Stat(filepath.Join(parent, backupVerificationFile))
	check(err)
	if (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) || recordBackupVerification(parent, filepath.Base(after), proof, 0, c.Vault) {
		t.Fatal("receipt must remain private and idempotent")
	}
	olderProof := verifyControllerBackup(before, filepath.Join(t.TempDir(), "older-isolated"), s.KeyFile)
	if recordBackupVerification(parent, filepath.Base(before), olderProof, 0, c.Vault) || get() != got {
		t.Fatal("a slower older drill displaced a newer recovery point")
	}

	controllerBackup(s, parent, 1)
	if _, err := lastVerifiedRecoveryPoint(parent, c.Vault); err == nil || exists(after) {
		t.Fatal("pruned backup mislabeled as a currently available recovery point")
	}
}

func TestBackupVerificationRejectsChangedSnapshotOrReceipt(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	s := c.Settings
	Traffic{s.TrafficDB, s.TrafficSnapshot}.Initialize()
	parent := t.TempDir()
	backup := controllerBackup(s, parent, 1)
	path := filepath.Join(backup, "traffic.db")
	original := read(path)
	proof := verifyControllerBackup(backup, filepath.Join(t.TempDir(), "isolated"), s.KeyFile)
	data := append([]byte(nil), original...)
	data[len(data)-1] ^= 1 // Same valid header and size; digest must reject.
	check(os.WriteFile(path, data, 0600))
	expectFault(t, "BACKUP_INVALID", func() {
		recordBackupVerification(parent, filepath.Base(backup), proof, 0, c.Vault)
	})
	badDest := filepath.Join(t.TempDir(), "bad")
	expectFault(t, "BACKUP_INVALID", func() {
		verifyControllerBackup(backup, badDest, s.KeyFile)
	})
	if exists(badDest) || exists(filepath.Join(parent, backupVerificationFile)) {
		t.Fatal("failed verify left a recovery claim or restore")
	}
	check(os.WriteFile(path, original, 0600))
	if !recordBackupVerification(parent, filepath.Base(backup), proof, 0, c.Vault) {
		t.Fatal("could not record intact snapshot")
	}
	receiptPath := filepath.Join(parent, backupVerificationFile)
	receipt := read(receiptPath)
	receipt[len(receipt)/2] ^= 1
	check(os.WriteFile(receiptPath, receipt, 0600))
	if _, err := lastVerifiedRecoveryPoint(parent, c.Vault); err == nil {
		t.Fatal("tampered receipt reported as verified")
	}
}

func TestBackupVerificationPrunesOnlyAfterNewVerifiedPoint(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	s := c.Settings
	Traffic{s.TrafficDB, s.TrafficSnapshot}.Initialize()
	parent := t.TempDir()
	runVerify := func(src string) string {
		return verifyControllerBackup(src, filepath.Join(t.TempDir(), "isolated"), s.KeyFile)
	}
	valid := controllerBackup(s, parent, 0)
	proof := runVerify(valid)
	if !recordBackupVerification(parent, filepath.Base(valid), proof, 1, c.Vault) {
		t.Fatal("could not establish verified recovery point")
	}
	before, err := lastVerifiedRecoveryPoint(parent, c.Vault)
	check(err)

	next := controllerBackup(s, parent, 0)
	nextProof := runVerify(next)
	path := filepath.Join(next, "traffic.db")
	original := read(path)
	damaged := append([]byte(nil), original...)
	damaged[len(damaged)-1] ^= 1
	check(os.WriteFile(path, damaged, 0600))
	expectFault(t, "BACKUP_INVALID", func() {
		recordBackupVerification(parent, filepath.Base(next), nextProof, 1, c.Vault)
	})
	stillLatest, err := lastVerifiedRecoveryPoint(parent, c.Vault)
	check(err)
	if !exists(valid) || stillLatest != before {
		t.Fatal("failed candidate displaced the last good recovery point")
	}

	check(os.WriteFile(path, original, 0600))
	if !recordBackupVerification(parent, filepath.Base(next), nextProof, 1, c.Vault) || exists(valid) {
		t.Fatal("successful candidate did not apply requested retention")
	}
	want, _ := readBackupManifest(next, c.Vault)
	after, err := lastVerifiedRecoveryPoint(parent, c.Vault)
	check(err)
	if after.BackupAt != want.CreatedAt {
		t.Fatal("wrong point reported after verified pruning")
	}
}
