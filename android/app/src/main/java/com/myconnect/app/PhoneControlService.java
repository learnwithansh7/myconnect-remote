package com.myconnect.app;

import android.accessibilityservice.AccessibilityService;
import android.accessibilityservice.GestureDescription;
import android.graphics.Path;
import android.util.DisplayMetrics;
import android.view.accessibility.AccessibilityEvent;

/**
 * Clean AccessibilityService allowing the user's paired PC to inject touch/nav
 * gestures ONLY when explicitly enabled by the user in Android Settings.
 */
public class PhoneControlService extends AccessibilityService {
    private static volatile PhoneControlService instance;

    public static PhoneControlService get() {
        return instance;
    }

    public static boolean isEnabled() {
        return instance != null;
    }

    @Override
    protected void onServiceConnected() {
        super.onServiceConnected();
        instance = this;
    }

    @Override
    public void onAccessibilityEvent(AccessibilityEvent event) {
        // Intentionally minimal — we do not read screen text or events.
    }

    @Override
    public void onInterrupt() {
    }

    @Override
    public void onDestroy() {
        if (instance == this) instance = null;
        super.onDestroy();
    }

    private float[] normToPx(float nx, float ny) {
        DisplayMetrics dm = getResources().getDisplayMetrics();
        float x = Math.max(0f, Math.min(dm.widthPixels - 1f, nx * dm.widthPixels));
        float y = Math.max(0f, Math.min(dm.heightPixels - 1f, ny * dm.heightPixels));
        return new float[]{x, y};
    }

    public boolean tap(float nx, float ny) {
        float[] p = normToPx(nx, ny);
        Path path = new Path();
        path.moveTo(p[0], p[1]);
        GestureDescription.StrokeDescription stroke = new GestureDescription.StrokeDescription(path, 0, 45);
        return dispatchGesture(new GestureDescription.Builder().addStroke(stroke).build(), null, null);
    }

    public boolean swipe(float nx1, float ny1, float nx2, float ny2, int durationMs) {
        float[] p1 = normToPx(nx1, ny1);
        float[] p2 = normToPx(nx2, ny2);
        Path path = new Path();
        path.moveTo(p1[0], p1[1]);
        path.lineTo(p2[0], p2[1]);
        int dur = Math.max(60, Math.min(1800, durationMs));
        GestureDescription.StrokeDescription stroke = new GestureDescription.StrokeDescription(path, 0, dur);
        return dispatchGesture(new GestureDescription.Builder().addStroke(stroke).build(), null, null);
    }

    public boolean doGlobal(String action) {
        if ("back".equals(action)) return performGlobalAction(GLOBAL_ACTION_BACK);
        if ("home".equals(action)) return performGlobalAction(GLOBAL_ACTION_HOME);
        if ("recents".equals(action)) return performGlobalAction(GLOBAL_ACTION_RECENTS);
        if ("notifications".equals(action)) return performGlobalAction(GLOBAL_ACTION_NOTIFICATIONS);
        return false;
    }
}
