package com.github.catvod.crawler;

/** Plugins may log request headers and cookies. Keep these callbacks private. */
public final class SpiderDebug {
    public static void log(String message) { }
    public static void log(Throwable error) { }
    public static void log(Exception error) { }
    public static void log(Object value) { }
}
