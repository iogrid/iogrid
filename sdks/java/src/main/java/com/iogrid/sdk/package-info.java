/**
 * Java SDK for the iogrid customer API.
 *
 * <p>Entry point: {@link com.iogrid.sdk.IogridClient}. Built on OkHttp 4
 * and Jackson 2; targets Java 17+.
 *
 * <pre>{@code
 * var c = IogridClient.builder().apiKey(apiKey).build();
 * var s = c.requestMobileSession(new Types.RequestMobileSessionRequest(
 *     customerId, "auto", clientPublicKey, apiKey, null));
 * }</pre>
 *
 * <p>This is the one call that works today. The server answers the others with
 * 404: {@code createWorkload}, {@code getWorkload},
 * {@code listWorkloads}, {@code cancelWorkload},
 * {@code streamWorkloadEvents}, {@code createApiKey}, {@code listApiKeys},
 * {@code deleteApiKey}, {@code getUsage}, {@code getInvoices}.
 */
package com.iogrid.sdk;
