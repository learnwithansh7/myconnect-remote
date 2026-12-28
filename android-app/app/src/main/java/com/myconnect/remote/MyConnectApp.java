package com.myconnect.remote;

import android.app.Application;
import android.os.Build;
import android.text.TextUtils;

import com.myconnect.remote.core.DebugLog;

public class MyConnectApp extends Application {

    @Override
    public void onCreate() {
        super.onCreate();
        DebugLog.init(this);
        DebugLog.info("APP", "Started MyConnect v2.1.0-p1 (" + Build.MANUFACTURER + " " + Build.MODEL
                + ", Android " + Build.VERSION.RELEASE + " / SDK " + Build.VERSION.SDK_INT
                + ", ABI: " + TextUtils.join(",", Build.SUPPORTED_ABIS) + ")");

        Thread.UncaughtExceptionHandler previous = Thread.getDefaultUncaughtExceptionHandler();
        Thread.setDefaultUncaughtExceptionHandler((thread, throwable) -> {
            DebugLog.error("CRASH", "Uncaught exception on thread " + thread.getName(), throwable);
            if (previous != null) {
                previous.uncaughtException(thread, throwable);
            }
        });
    }
}
