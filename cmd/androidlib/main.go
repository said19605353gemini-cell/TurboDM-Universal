//go:build android

package main

/*
#include "jni_helpers.h"
*/
import "C"

import (
	"sync"
	"turbodm/internal/manager"
	"turbodm/internal/server"
)

var (
	mu     sync.Mutex
	mgr    *manager.DownloadManager
	srv    *server.Server
	portNo int
)

//export Java_com_turbodm_app_TurboCore_nativeStart
func Java_com_turbodm_app_TurboCore_nativeStart(env *C.JNIEnv, clazz C.jclass, jDataDir C.jstring, jDlDir C.jstring, jPort C.jint) C.jint {
	cData := C.jni_get_utf_chars(env, jDataDir)
	cDl := C.jni_get_utf_chars(env, jDlDir)
	var dataDir, dlDir string
	if cData != nil {
		dataDir = C.GoString(cData)
	}
	if cDl != nil {
		dlDir = C.GoString(cDl)
	}
	C.jni_release_utf_chars(env, jDataDir, cData)
	C.jni_release_utf_chars(env, jDlDir, cDl)

	mu.Lock()
	defer mu.Unlock()
	if srv != nil {
		return C.jint(portNo)
	}

	mgr = manager.New(dataDir, dlDir)
	srv = server.New(mgr)
	wantPort := int(jPort)
	if err := srv.Start("127.0.0.1", wantPort); err != nil {
		if err2 := srv.Start("127.0.0.1", 0); err2 != nil {
			mgr.Shutdown()
			mgr = nil
			srv = nil
			return -1
		}
	}
	portNo = srv.Port()
	return C.jint(portNo)
}

//export Java_com_turbodm_app_TurboCore_nativeStop
func Java_com_turbodm_app_TurboCore_nativeStop(env *C.JNIEnv, clazz C.jclass) {
	mu.Lock()
	defer mu.Unlock()
	if srv != nil {
		srv.Stop()
		srv = nil
	}
	if mgr != nil {
		mgr.Shutdown()
		mgr = nil
	}
	portNo = 0
}

func main() {}
