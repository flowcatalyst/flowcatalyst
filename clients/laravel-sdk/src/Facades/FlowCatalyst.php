<?php

declare(strict_types=1);

namespace FlowCatalyst\Facades;

use FlowCatalyst\Client\Admin;
use FlowCatalyst\Client\FlowCatalystClient;
use FlowCatalyst\Client\Resources\Applications;
use FlowCatalyst\Client\Resources\DispatchPools;
use FlowCatalyst\Client\Resources\EventTypes;
use FlowCatalyst\Client\Resources\SearchableKeys;
use FlowCatalyst\Client\Resources\IngestionSets;
use FlowCatalyst\Client\Resources\Ingestions;
use FlowCatalyst\Client\Resources\Permissions;
use FlowCatalyst\Client\Resources\Roles;
use FlowCatalyst\Client\Resources\Subscriptions;
use Illuminate\Support\Facades\Facade;

/**
 * @method static Admin admin()
 * @method static EventTypes eventTypes()
 * @method static SearchableKeys searchableKeys()
 * @method static Ingestions ingestions()
 * @method static IngestionSets ingestionSets()
 * @method static Subscriptions subscriptions()
 * @method static DispatchPools dispatchPools()
 * @method static \FlowCatalyst\Client\Resources\DispatchJobs dispatchJobs()
 * @method static Roles roles()
 * @method static Permissions permissions()
 * @method static Applications applications()
 * @method static \FlowCatalyst\Client\Resources\FieldWorkers fieldWorkers()
 * @method static \FlowCatalyst\Client\Resources\FieldDevices fieldDevices()
 * @method static \FlowCatalyst\Client\Resources\FieldPolicies fieldPolicies()
 * @method static \FlowCatalyst\Client\Resources\FieldTokens fieldTokens()
 * @method static \FlowCatalyst\Generated\Model\FieldTokenIntrospectResponse|null introspectFieldToken(string $token)
 * @method static array request(string $method, string $endpoint, array $options = [], bool $repeatable = false)
 *
 * @see FlowCatalystClient
 */
class FlowCatalyst extends Facade
{
    /**
     * Get the registered name of the component.
     */
    protected static function getFacadeAccessor(): string
    {
        return FlowCatalystClient::class;
    }
}
