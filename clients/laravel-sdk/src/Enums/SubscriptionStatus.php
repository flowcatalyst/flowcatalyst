<?php

declare(strict_types=1);

namespace FlowCatalyst\Enums;

enum SubscriptionStatus: string
{
    /**
     * Subscription is active and will create dispatch jobs for matching events.
     */
    case ACTIVE = 'ACTIVE';

    /**
     * Subscription is paused (held): dispatch jobs are still created for
     * matching events and wait, pending, until it is resumed.
     */
    case PAUSED = 'PAUSED';

    /**
     * Subscription is disabled (off): no dispatch jobs are created until it
     * is enabled. Events stay available for replay after enabling.
     */
    case DISABLED = 'DISABLED';
}
