package runner

import (
	"fmt"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Tree is a started command with every process that it starts, held in a
// job object. A process that outlives its parent stays in the job.
type Tree struct {
	job windows.Handle
}

// jobAccounting is JOBOBJECT_BASIC_ACCOUNTING_INFORMATION, which x/sys
// lacks.
type jobAccounting struct {
	TotalUserTime, TotalKernelTime                       int64
	ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime   int64
	TotalPageFaultCount, TotalProcesses, ActiveProcesses uint32
	TotalTerminatedProcesses                             uint32
}

// jobProcessList is the header of JOBOBJECT_BASIC_PROCESS_ID_LIST, which
// x/sys lacks. The process IDs follow it as ULONG_PTR values.
type jobProcessList struct {
	Assigned, Listed uint32
}

// maxWaitObjects is MAXIMUM_WAIT_OBJECTS, the most handles that one
// WaitForMultipleObjects call accepts.
const maxWaitObjects = 64

// StartTree starts cmd so that End can end every process it starts. cmd
// starts suspended and resumes once it is in the job, so each process it
// starts joins the job too.
func StartTree(cmd *exec.Cmd) (*Tree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("creating a job object: %w", err)
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	if err := join(job, uint32(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = windows.CloseHandle(job)
		return nil, err
	}
	return &Tree{job}, nil
}

// join puts the suspended process pid in job and resumes its threads.
func join(job windows.Handle, pid uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return fmt.Errorf("opening process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		return fmt.Errorf("adding process %d to a job object: %w", pid, err)
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(snap) }()
	resumed := false
	e := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err := windows.Thread32First(snap, &e); err == nil; err = windows.Thread32Next(snap, &e) {
		if e.OwnerProcessID != pid {
			continue
		}
		t, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, e.ThreadID)
		if err != nil {
			return fmt.Errorf("opening thread %d of process %d: %w", e.ThreadID, pid, err)
		}
		_, err = windows.ResumeThread(t)
		_ = windows.CloseHandle(t)
		if err != nil {
			return fmt.Errorf("resuming process %d: %w", pid, err)
		}
		resumed = true
	}
	if !resumed {
		return fmt.Errorf("process %d has no thread to resume", pid)
	}
	return nil
}

// End ends every process in the tree, waits up to DefaultKillWait for them
// to exit, and releases the tree. It waits on each process's handle,
// because a process leaves the job's count of active processes before its
// handle is signaled.
func (t *Tree) End() error {
	defer t.Close()
	deadline := time.Now().Add(DefaultKillWait)
	ids, err := jobProcesses(t.job)
	if err != nil {
		return err
	}
	var handles []windows.Handle
	defer func() {
		for _, h := range handles {
			_ = windows.CloseHandle(h)
		}
	}()
	for _, id := range ids {
		// A process that can't be opened has already exited.
		if h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, id); err == nil {
			handles = append(handles, h)
		}
	}
	if err := windows.TerminateJobObject(t.job, 1); err != nil {
		return fmt.Errorf("ending a job object's processes: %w", err)
	}
	if err := waitHandles(handles, deadline); err != nil {
		return err
	}
	// A process that started between the list and the termination is
	// missing from handles.
	for {
		var info jobAccounting
		if err := windows.QueryInformationJobObject(t.job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
			return fmt.Errorf("reading a job object's processes: %w", err)
		}
		if info.ActiveProcesses == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%d processes still run %s after they were told to end", info.ActiveProcesses, DefaultKillWait)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// jobProcesses lists the IDs of the processes in job.
func jobProcesses(job windows.Handle) ([]uint32, error) {
	header := int(unsafe.Sizeof(jobProcessList{}) / unsafe.Sizeof(uintptr(0)))
	n := 64
	for {
		buf := make([]uintptr, header+n)
		err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&buf[0])), uint32(uintptr(len(buf))*unsafe.Sizeof(buf[0])), nil)
		list := (*jobProcessList)(unsafe.Pointer(&buf[0]))
		if err != nil && err != windows.ERROR_MORE_DATA {
			return nil, fmt.Errorf("listing a job object's processes: %w", err)
		}
		if err == windows.ERROR_MORE_DATA || list.Listed < list.Assigned {
			n = max(2*n, int(list.Assigned))
			continue
		}
		ids := make([]uint32, list.Listed)
		for i := range ids {
			ids[i] = uint32(buf[header+i])
		}
		return ids, nil
	}
}

// waitHandles waits until every process handle in handles is signaled, or
// until deadline.
func waitHandles(handles []windows.Handle, deadline time.Time) error {
	for len(handles) > 0 {
		batch := handles[:min(len(handles), maxWaitObjects)]
		ms := uint32(max(time.Until(deadline), 0).Milliseconds())
		ev, err := windows.WaitForMultipleObjects(batch, true, ms)
		if err != nil {
			return fmt.Errorf("waiting for a job object's processes: %w", err)
		}
		if ev == waitTimeout {
			running := 0
			for _, h := range handles {
				if ev, err := windows.WaitForSingleObject(h, 0); err == nil && ev == waitTimeout {
					running++
				}
			}
			return fmt.Errorf("%d processes still run %s after they were told to end", running, DefaultKillWait)
		}
		handles = handles[len(batch):]
	}
	return nil
}

// Close releases the tree and leaves its processes running. The job lacks
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, so closing it ends nothing.
func (t *Tree) Close() {
	if t.job != 0 {
		_ = windows.CloseHandle(t.job)
		t.job = 0
	}
}
