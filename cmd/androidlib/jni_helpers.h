#ifndef TURBODM_JNI_HELPERS_H
#define TURBODM_JNI_HELPERS_H

#include <jni.h>

static inline const char* jni_get_utf_chars(JNIEnv* env, jstring s) {
    if (!env || !s) return NULL;
    return (*env)->GetStringUTFChars(env, s, NULL);
}

static inline void jni_release_utf_chars(JNIEnv* env, jstring s, const char* c) {
    if (!env || !s || !c) return;
    (*env)->ReleaseStringUTFChars(env, s, c);
}

#endif
