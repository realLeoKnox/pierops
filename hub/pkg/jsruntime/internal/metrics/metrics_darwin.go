//go:build darwin && cgo

package metrics

/*
#include <mach/mach.h>
#include <stdlib.h>
#include <time.h>
#include <unistd.h>

static kern_return_t resident_bytes(uint64_t *rss) {
	mach_task_basic_info_data_t info;
	mach_msg_type_number_t count = MACH_TASK_BASIC_INFO_COUNT;
	kern_return_t result = task_info(mach_task_self(), MACH_TASK_BASIC_INFO, (task_info_t)&info, &count);
	if (result == KERN_SUCCESS) *rss = info.resident_size;
	return result;
}

static kern_return_t system_stats(uint64_t *free_bytes, natural_t *cores, processor_info_array_t *ticks, mach_msg_type_number_t *size) {
	host_t host = mach_host_self();
	vm_statistics64_data_t vm;
	mach_msg_type_number_t count = HOST_VM_INFO64_COUNT;
	kern_return_t result = host_statistics64(host, HOST_VM_INFO64, (host_info64_t)&vm, &count);
	if (result == KERN_SUCCESS) {
		*free_bytes = (uint64_t)vm.free_count * vm_page_size;
		result = host_processor_info(host, PROCESSOR_CPU_LOAD_INFO, cores, ticks, size);
	}
	mach_port_deallocate(mach_task_self(), host);
	return result;
}

static void release_ticks(processor_info_array_t ticks, mach_msg_type_number_t size) {
	vm_deallocate(mach_task_self(), (vm_address_t)ticks, size * sizeof(*ticks));
}
*/
import "C"

import (
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func ReadProcess() (Process, error) {
	var usage unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &usage); err != nil {
		return Process{}, err
	}
	var rss C.uint64_t
	if rc := C.resident_bytes(&rss); rc != C.KERN_SUCCESS {
		return Process{}, fmt.Errorf("task_info: %d", rc)
	}
	// Darwin reports peak RSS in bytes. Node exposes maxRSS in KiB.
	return Process{
		UserCPU: time.Duration(usage.Utime.Nano()), SystemCPU: time.Duration(usage.Stime.Nano()),
		MaxRSS: uint64(usage.Maxrss) / 1024, RSS: uint64(rss),
		MinorPageFault: usage.Minflt, MajorPageFault: usage.Majflt,
		FSRead: usage.Inblock, FSWrite: usage.Oublock,
		VoluntarySwitches: usage.Nvcsw, InvoluntarySwitches: usage.Nivcsw,
	}, nil
}

func ReadSystem() (System, error) {
	var s System
	var err error
	if s.TotalMem, err = unix.SysctlUint64("hw.memsize"); err != nil {
		return System{}, err
	}
	if s.Release, err = unix.Sysctl("kern.osrelease"); err != nil {
		return System{}, err
	}
	if s.Version, err = unix.Sysctl("kern.version"); err != nil {
		return System{}, err
	}
	s.Uptime = float64(C.clock_gettime_nsec_np(C.CLOCK_MONOTONIC)) / 1e9
	var load [3]C.double
	if C.getloadavg(&load[0], 3) != 3 {
		return System{}, fmt.Errorf("getloadavg failed")
	}
	for i, v := range load {
		s.LoadAvg[i] = float64(v)
	}
	model, err := unix.Sysctl("machdep.cpu.brand_string")
	if err != nil {
		model, _ = unix.Sysctl("hw.model")
	}
	hz, _ := unix.SysctlUint64("hw.cpufrequency")
	var free C.uint64_t
	var cores C.natural_t
	var ticks C.processor_info_array_t
	var size C.mach_msg_type_number_t
	if rc := C.system_stats(&free, &cores, &ticks, &size); rc != C.KERN_SUCCESS {
		return System{}, fmt.Errorf("Mach host metrics: %d", rc)
	}
	defer C.release_ticks(ticks, size)
	freq := C.sysconf(C._SC_CLK_TCK)
	if freq <= 0 || cores == 0 || int(size) != int(cores)*C.CPU_STATE_MAX {
		return System{}, fmt.Errorf("invalid CPU counters")
	}
	s.FreeMem = uint64(free)
	values := unsafe.Slice(ticks, int(size))
	for i := 0; i < len(values); i += C.CPU_STATE_MAX {
		ms := func(state int) uint64 { return uint64(uint32(values[i+state])) * 1000 / uint64(freq) }
		s.CPUs = append(s.CPUs, CPUInfo{Model: model, Speed: int(hz / 1e6), Times: map[string]uint64{
			"user": ms(C.CPU_STATE_USER), "nice": ms(C.CPU_STATE_NICE), "sys": ms(C.CPU_STATE_SYSTEM), "idle": ms(C.CPU_STATE_IDLE), "irq": 0,
		}})
	}
	return s, nil
}
