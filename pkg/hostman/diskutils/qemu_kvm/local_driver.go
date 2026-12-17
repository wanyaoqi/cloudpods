// Copyright 2019 Yunion
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package qemu_kvm

import (
	"strings"
	"time"

	"yunion.io/x/log"
	"yunion.io/x/pkg/errors"

	computeapi "yunion.io/x/onecloud/pkg/apis/compute"
	"yunion.io/x/onecloud/pkg/hostman/diskutils/fsutils"
	"yunion.io/x/onecloud/pkg/hostman/diskutils/fsutils/driver"
	"yunion.io/x/onecloud/pkg/hostman/guestfs/fsdriver"
	"yunion.io/x/onecloud/pkg/hostman/guestfs/kvmpart"
	"yunion.io/x/onecloud/pkg/hostman/hostdeployer/apis"
	"yunion.io/x/onecloud/pkg/util/procutils"
	"yunion.io/x/onecloud/pkg/util/stringutils2"
)

type LocalDiskDriver struct {
	diskPath      string
	partitions    []fsdriver.IDiskPartition
	lvmPartitions []fsdriver.IDiskPartition
}

func NewLocalDiskDriver() *LocalDiskDriver {
	return &LocalDiskDriver{
		partitions:    make([]fsdriver.IDiskPartition, 0),
		lvmPartitions: make([]fsdriver.IDiskPartition, 0),
	}
}

func (d *LocalDiskDriver) Connect(desc *apis.GuestDesc, diskId string) error {
	d.partitions = nil
	d.lvmPartitions = nil
	d.diskPath = ""
	if desc != nil && desc.Hypervisor == computeapi.HYPERVISOR_BAREMETAL {
		if len(desc.Disks) == 0 || desc.Disks[0] == nil || desc.Disks[0].Path == "" {
			return errors.Error("baremetal root disk path is missing")
		}
		d.diskPath = desc.Disks[0].Path
	}
	cmd := procutils.NewCommand("lsblk", "-nrpo", "PATH")
	if d.diskPath != "" {
		cmd = procutils.NewCommand("lsblk", "-nrpo", "PATH", d.diskPath)
	}
	out, err := cmd.Output()
	if err != nil {
		return errors.Wrap(err, "list local disk devices")
	}
	lines := strings.Split(string(out), "\n")
	partDevs := make([]string, 0)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "/dev/sd") || strings.HasPrefix(line, "/dev/nvme") || strings.HasPrefix(line, "/dev/vd") {
			partDevs = append(partDevs, line)
		}
	}
	sortPartDevs := stringutils2.NewSortedStrings(partDevs)
	for _, partDev := range sortPartDevs {
		part := kvmpart.NewKVMGuestDiskPartition(partDev, "", false)
		d.partitions = append(d.partitions, part)
		log.Infof("found part dev %s", part.GetPartDev())
	}
	d.setupLVMS()
	if len(d.lvmPartitions) > 0 {
		d.partitions = append(d.partitions, d.lvmPartitions...)
	}
	return nil
}

func (d *LocalDiskDriver) Disconnect() error {
	return nil
}

func (d *LocalDiskDriver) GetPartitions() []fsdriver.IDiskPartition {
	return d.partitions
}

func (d *LocalDiskDriver) IsLVMPartition() bool {
	return len(d.lvmPartitions) > 0
}

func (d *LocalDiskDriver) Zerofree() {
	startTime := time.Now()
	for _, part := range d.partitions {
		part.Zerofree()
	}
	log.Infof("Zerofree %d partitions takes %f seconds", len(d.partitions), time.Now().Sub(startTime).Seconds())
}

func (d *LocalDiskDriver) ResizePartition(diskId string, rootPartDev string) error {
	fsutilDriver := fsutils.NewFsutilDriver(driver.NewProcDriver())
	log.Infof("ResizePartition disk id %s", diskId)
	if d.diskPath != "" {
		return fsutilDriver.ResizeRootFs(d.diskPath, rootPartDev)
	}
	if len(diskId) > 0 {
		return fsutilDriver.ResizeDiskWithDiskId(diskId, rootPartDev, false)
	}
	return fsutilDriver.ResizeDiskWithDevice("/dev/sda", rootPartDev, false)
}

func (d *LocalDiskDriver) FormatPartition(fs, uuid string, features *apis.FsFeatures) error {
	return fsutils.FormatPartition("/dev/sda1", fs, uuid, features)
}

func (d *LocalDiskDriver) MakePartition(fs string) error {
	return fsutils.Mkpartition("/dev/sda", fs)
}

func (d *LocalDiskDriver) DetectIsUEFISupport(rootfs fsdriver.IRootFsDriver) bool {
	return fsutils.DetectIsUEFISupport(rootfs, d.GetPartitions())
}

func (d *LocalDiskDriver) DetectIsBIOSSupport(rootfs fsdriver.IRootFsDriver) bool {
	return fsutils.DetectIsBIOSSupport("/dev/sda", rootfs)
}

func (d *LocalDiskDriver) MountRootfs(readonly bool) (fsdriver.IRootFsDriver, error) {
	rootFs, err := fsutils.MountRootfs(readonly, d.GetPartitions())
	if err != nil {
		return nil, errors.Wrap(err, "fsutils.MountRootfs")
	}
	if !readonly && rootFs.MountProcfs() {
		err = fsutils.MountProcfs(rootFs.GetPartition().GetMountPath())
		if err != nil {
			log.Errorf("failed to mount procfs %s: %s", rootFs.GetPartition().GetMountPath(), err)
		} else {
			log.Infof("mount procfs %s successfully", rootFs.GetPartition().GetMountPath())
		}
	}
	return rootFs, nil
}

func (d *LocalDiskDriver) UmountRootfs(fd fsdriver.IRootFsDriver) error {
	if fd.MountProcfs() {
		if err := fsutils.UmountProcfs(fd.GetPartition().GetMountPath()); err != nil {
			log.Errorf("failed to umount procfs %s: %s", fd.GetPartition().GetMountPath(), err)
		} else {
			log.Infof("umount procfs %s successfully", fd.GetPartition().GetMountPath())
		}
	}
	if part := fd.GetPartition(); part != nil {
		return part.Umount()
	}
	return nil
}

func (d *LocalDiskDriver) DeployGuestfs(req *apis.DeployParams) (res *apis.DeployGuestFsResponse, err error) {
	return fsutils.DeployGuestfs(d, req)
}

func (d *LocalDiskDriver) ResizeFs(req *apis.ResizeFsParams) (*apis.Empty, error) {
	var diskId string
	if req.DiskInfo != nil {
		diskId = req.DiskInfo.DiskId
		if req.DiskInfo.Path != "" && d.diskPath != "" && req.DiskInfo.Path != d.diskPath {
			return nil, errors.Error("resize disk path differs from connected root disk")
		}
	}
	return fsutils.ResizeFs(d, diskId)
}

func (d *LocalDiskDriver) SaveToGlance(req *apis.SaveToGlanceParams) (*apis.SaveToGlanceResponse, error) {
	return fsutils.SaveToGlance(d, req)
}

func (d *LocalDiskDriver) FormatFs(req *apis.FormatFsParams) (*apis.Empty, error) {
	return fsutils.FormatFs(d, req)
}

func (d *LocalDiskDriver) ProbeImageInfo(req *apis.ProbeImageInfoPramas) (*apis.ImageInfo, error) {
	return fsutils.ProbeImageInfo(d)
}

func (d *LocalDiskDriver) setupLVMS() {
	fsutilDriver := fsutils.NewFsutilDriver(driver.NewProcDriver())
	for _, part := range d.partitions {
		vg, err := fsutils.FindVg(part.GetPartDev())
		if err != nil {
			log.Infof("failed find vg %s", err)
			continue
		}
		if vg == nil {
			continue
		}

		log.Infof("found vg %s from %s", vg.VgName, part.GetPartDev())
		err = fsutils.VgActive(vg.VgName)
		if err != nil {
			log.Infof("failed active vg %s: %s", vg.VgName, err)
			continue
		}
		lvs, err := fsutilDriver.GetVgLvs(vg.VgName)
		if err != nil {
			log.Infof("failed get vg lvs %s: %s", vg.VgName, err)
			continue
		}
		log.Infof("found lvs %v from vg %s", lvs, vg.VgName)
		for _, lv := range lvs {
			lvmpart := kvmpart.NewKVMGuestDiskPartition(lv.LvPath, "", true)
			d.lvmPartitions = append(d.lvmPartitions, lvmpart)
			log.Infof("found lvm part dev %v", lvmpart.GetPartDev())
		}
	}
}
