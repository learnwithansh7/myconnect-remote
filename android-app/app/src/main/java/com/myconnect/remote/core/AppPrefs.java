package com.myconnect.remote.core;

import android.content.Context;
import android.content.SharedPreferences;

public final class AppPrefs {

    public static final String PREFS_NAME = "myconnect_prefs";
    public static final String KEY_SERVER_URL = "server_url";
    public static final String KEY_LAST_OK_URL = "last_ok_url";
    public static final String KEY_LAST_CHECK_MS = "last_check_ms";
    public static final String DEFAULT_BASE_URL = "https://your-host.ts.net";

    private AppPrefs() {}

    private static SharedPreferences prefs(Context ctx) {
        return ctx.getApplicationContext().getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
    }

    public static String getBaseUrl(Context ctx) {
        String raw = prefs(ctx).getString(KEY_SERVER_URL, DEFAULT_BASE_URL);
        return normalizeBaseUrl(raw);
    }

    public static String saveBaseUrl(Context ctx, String rawUrl) {
        String clean = normalizeBaseUrl(rawUrl);
        prefs(ctx).edit().putString(KEY_SERVER_URL, clean).apply();
        return clean;
    }

    public static void recordHealthCheck(Context ctx, String baseUrl, boolean ok) {
        SharedPreferences.Editor ed = prefs(ctx).edit().putLong(KEY_LAST_CHECK_MS, System.currentTimeMillis());
        if (ok && baseUrl != null) {
            ed.putString(KEY_LAST_OK_URL, baseUrl);
        }
        ed.apply();
    }

    public static long getLastCheckMs(Context ctx) {
        return prefs(ctx).getLong(KEY_LAST_CHECK_MS, 0L);
    }

    public static String normalizeBaseUrl(String raw) {
        if (raw == null) return DEFAULT_BASE_URL;
        String s = raw.trim();
        if (s.isEmpty()) return DEFAULT_BASE_URL;

        if (!s.startsWith("http://") && !s.startsWith("https://")) {
            // Use http:// for plain local LAN / loopback / IP addresses, https:// otherwise
            String lower = s.toLowerCase();
            boolean looksLocal = lower.startsWith("192.168.")
                    || lower.startsWith("10.")
                    || lower.startsWith("127.")
                    || lower.startsWith("localhost")
                    || lower.startsWith("100.");
            s = (looksLocal ? "http://" : "https://") + s;
        }

        // Strip trailing slashes
        while (s.endsWith("/")) {
            s = s.substring(0, s.length() - 1);
        }
        // Strip legacy /app suffix if user pasted old web URL
        if (s.endsWith("/app")) {
            s = s.substring(0, s.length() - 4);
        }
        while (s.endsWith("/")) {
            s = s.substring(0, s.length() - 1);
        }
        return s;
    }
}
