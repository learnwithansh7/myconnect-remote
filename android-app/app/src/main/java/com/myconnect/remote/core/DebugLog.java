package com.myconnect.remote.core;

import android.content.Context;
import android.os.Handler;
import android.os.Looper;

import java.io.BufferedReader;
import java.io.File;
import java.io.FileReader;
import java.io.FileWriter;
import java.io.PrintWriter;
import java.io.StringWriter;
import java.text.SimpleDateFormat;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Date;
import java.util.List;
import java.util.Locale;

public final class DebugLog {

    public interface Listener {
        void onLogUpdated();
    }

    private static final int MAX_ENTRIES = 300;
    private static final ArrayDeque<String> ENTRIES = new ArrayDeque<>(MAX_ENTRIES);
    private static final List<Listener> LISTENERS = new ArrayList<>();
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final SimpleDateFormat FMT = new SimpleDateFormat("HH:mm:ss.SSS", Locale.US);

    private static File sLogFile;
    private static int sWarnErrorCount = 0;

    private DebugLog() {}

    public static synchronized void init(Context ctx) {
        if (sLogFile != null) return;
        sLogFile = new File(ctx.getFilesDir(), "debug_log.txt");
        if (sLogFile.exists() && sLogFile.length() > 0) {
            try (BufferedReader br = new BufferedReader(new FileReader(sLogFile))) {
                String line;
                while ((line = br.readLine()) != null) {
                    addInternal(line, false);
                }
            } catch (Exception ignored) {
            }
        }
    }

    public static void info(String tag, String msg) {
        append("I", tag, msg, null);
    }

    public static void warn(String tag, String msg) {
        append("W", tag, msg, null);
    }

    public static void error(String tag, String msg, Throwable t) {
        append("E", tag, msg, t);
    }

    private static void append(String level, String tag, String msg, Throwable t) {
        String ts;
        synchronized (FMT) {
            ts = FMT.format(new Date());
        }
        StringBuilder sb = new StringBuilder();
        sb.append(ts).append(" [").append(level).append("/").append(tag).append("] ").append(msg);
        if (t != null) {
            StringWriter sw = new StringWriter();
            t.printStackTrace(new PrintWriter(sw));
            String stack = sw.toString();
            if (stack.length() > 1000) {
                stack = stack.substring(0, 1000) + "...";
            }
            sb.append("\n").append(stack.trim());
        }
        String line = sb.toString();
        synchronized (DebugLog.class) {
            if ("W".equals(level) || "E".equals(level)) {
                sWarnErrorCount++;
            }
            addInternal(line, true);
        }
        notifyListeners();
    }

    private static void addInternal(String line, boolean persist) {
        if (ENTRIES.size() >= MAX_ENTRIES) {
            ENTRIES.removeFirst();
        }
        ENTRIES.addLast(line);
        if (persist && sLogFile != null) {
            try (FileWriter fw = new FileWriter(sLogFile, true)) {
                fw.write(line);
                fw.write('\n');
            } catch (Exception ignored) {
            }
        }
    }

    public static synchronized String getAllText() {
        if (ENTRIES.isEmpty()) return "(no log entries yet)";
        StringBuilder sb = new StringBuilder();
        for (String s : ENTRIES) {
            sb.append(s).append('\n');
        }
        return sb.toString();
    }

    public static synchronized int getCount() {
        return ENTRIES.size();
    }

    public static synchronized int getWarnErrorCount() {
        return sWarnErrorCount;
    }

    public static synchronized void clear() {
        ENTRIES.clear();
        sWarnErrorCount = 0;
        if (sLogFile != null && sLogFile.exists()) {
            //noinspection ResultOfMethodCallIgnored
            sLogFile.delete();
        }
        notifyListeners();
    }

    public static synchronized void addListener(Listener l) {
        if (l != null && !LISTENERS.contains(l)) {
            LISTENERS.add(l);
        }
    }

    public static synchronized void removeListener(Listener l) {
        LISTENERS.remove(l);
    }

    private static void notifyListeners() {
        List<Listener> snapshot;
        synchronized (DebugLog.class) {
            snapshot = new ArrayList<>(LISTENERS);
        }
        if (snapshot.isEmpty()) return;
        MAIN.post(() -> {
            for (Listener l : snapshot) {
                l.onLogUpdated();
            }
        });
    }
}
