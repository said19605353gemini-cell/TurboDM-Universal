package com.turbodm.app

object TurboCore {
    init {
        System.loadLibrary("turbodm")
    }

    @JvmStatic
    external fun nativeStart(dataDir: String, downloadDir: String, port: Int): Int

    @JvmStatic
    external fun nativeStop()
}
