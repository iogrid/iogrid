// What Kotlin calls (io.iogrid.vpn.tunnel.Engine), handed on to main.go.
#include <jni.h>
#include <stdlib.h>
#include "_cgo_export.h"

#define CALL(type, name) JNIEXPORT type JNICALL Java_io_iogrid_vpn_tunnel_Engine_##name
#define TEXT(name) (char *)(name##Text = (*env)->GetStringUTFChars(env, name, NULL))
#define DONE(name) (*env)->ReleaseStringUTFChars(env, name, name##Text)

static jstring handOver(JNIEnv *env, char *text) {
	if (text == NULL) return NULL;
	jstring out = (*env)->NewStringUTF(env, text);
	free(text);
	return out;
}

CALL(jint, start)(JNIEnv *env, jobject self, jint descriptor) { return iogridStart(descriptor); }

CALL(jintArray, prepare)(JNIEnv *env, jobject self, jint number, jstring settings) {
	const char *settingsText;
	int sockets[8];
	int count = iogridPrepare(number, TEXT(settings), sockets, 8);
	DONE(settings);
	if (count < 0) return NULL;
	jintArray out = (*env)->NewIntArray(env, count);
	if (out != NULL) (*env)->SetIntArrayRegion(env, out, 0, count, sockets);
	return out;
}

CALL(jint, set)(JNIEnv *env, jobject self, jint number, jstring settings) {
	const char *settingsText;
	int out = iogridSet(number, TEXT(settings));
	DONE(settings);
	return out;
}

CALL(void, moved)(JNIEnv *env, jobject self, jint number) { iogridMoved(number); }

CALL(jstring, counters)(JNIEnv *env, jobject self, jint number) { return handOver(env, iogridCounters(number)); }

CALL(void, stop)(JNIEnv *env, jobject self, jint number) { iogridStop(number); }

CALL(jstring, newKey)(JNIEnv *env, jobject self) { return handOver(env, iogridNewKey()); }

CALL(jstring, publicKey)(JNIEnv *env, jobject self, jstring private) {
	const char *privateText;
	char *out = iogridPublicKey(TEXT(private));
	DONE(private);
	return handOver(env, out);
}

CALL(jstring, question)(JNIEnv *env, jobject self) { return handOver(env, iogridQuestion()); }

CALL(jstring, secondKey)(JNIEnv *env, jobject self, jstring seed, jstring sealed, jstring theirs, jstring mine) {
	const char *seedText, *sealedText, *theirsText, *mineText;
	char *out = iogridSecondKey(TEXT(seed), TEXT(sealed), TEXT(theirs), TEXT(mine));
	DONE(seed);
	DONE(sealed);
	DONE(theirs);
	DONE(mine);
	return handOver(env, out);
}
