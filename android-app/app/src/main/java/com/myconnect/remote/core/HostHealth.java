package com.myconnect.remote.core;

public final class HostHealth {
    public boolean ok;
    public String checkedUrl = "";
    public int httpCode = 0;
    public long latencyMs = -1;
    public String errorMessage = "";

    // Fields from GET /api/health
    public String version = "";
    public String mode = "";
    public String capture = "";
    public String encoder = "";
    public boolean ffmpegFound = false;
    public boolean audioAvailable = false;
    public boolean turnConfigured = false;
    public boolean googleOauthConfigured = false;
    public int activeViewers = 0;
    public long uptimeSec = 0;

    // Extra field from GET /api/public/config
    public boolean allowPublicSignup = false;
    public boolean publicConfigLoaded = false;

    public String rawHealthJson = "";

    public String formatUptime() {
        long s = Math.max(0, uptimeSec);
        long h = s / 3600;
        long m = (s % 3600) / 60;
        long sec = s % 60;
        if (h > 0) return h + "h " + m + "m " + sec + "s";
        if (m > 0) return m + "m " + sec + "s";
        return sec + "s";
    }
}
